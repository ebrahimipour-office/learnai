package library

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"learninghub/internal/domain"
	"learninghub/internal/fsx"
	"learninghub/internal/services/roadmaps"
)

// MaxBytes caps content.json of one shared course.
const MaxBytes = 32 << 20

// ErrTooLarge: the course is over MaxBytes.
var ErrTooLarge = errors.New("course is too large to share")

const (
	contentFile = "content.json"
	courseFile  = "course.json" // written last: a folder without it is an unfinished publish
)

// Course describes a shared course. Put fills N, the counts, Created and SHA256.
type Course struct {
	N           int       `json:"-"` // folder number
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Language    string    `json:"language"`
	Publisher   int64     `json:"publisher"` // user id
	Topics      int       `json:"topics"`
	Lessons     int       `json:"lessons"`
	Sets        int       `json:"sets"`
	Created     time.Time `json:"created"`
	SHA256      string    `json:"sha256"` // of content.json
}

// Store keeps the shared courses of a server, one folder <n>/ each. It is safe for concurrent use.
type Store struct {
	root *fsx.Root
	mu   sync.Mutex
	last int // highest number given out
}

// OpenStore opens the store in dir (<base_dir>/shared) and removes publishes a crash left unfinished.
func OpenStore(dir string) (*Store, error) {
	root, err := fsx.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	s := &Store{root: root}
	nums, err := s.numbers()
	if err != nil {
		root.Close()
		return nil, err
	}
	for _, n := range nums {
		// shortcut: a removed highest number is given out again after a restart, so a page opened before both
		// could add the wrong course; keep a counter file if that ever happens.
		s.last = max(s.last, n)
		if _, err := root.Stat(rel(n, courseFile)); errors.Is(err, fs.ErrNotExist) {
			if err := s.clear(n); err != nil {
				slog.Warn("Removing an unfinished shared course failed", "course", n, "error", err)
			}
		}
	}
	return s, nil
}

func (s *Store) Close() error { return s.root.Close() }

func rel(n int, name string) string { return strconv.Itoa(n) + "/" + name }

func (s *Store) numbers() ([]int, error) {
	es, err := fs.ReadDir(s.root.FS(), ".")
	if err != nil {
		return nil, err
	}
	var out []int
	for _, e := range es {
		if n, err := strconv.Atoi(e.Name()); err == nil && n > 0 && strconv.Itoa(n) == e.Name() && e.IsDir() {
			out = append(out, n)
		}
	}
	return out, nil
}

// clear deletes the files of folder n and the folder.
func (s *Store) clear(n int) error {
	dir := strconv.Itoa(n)
	es, err := fs.ReadDir(s.root.FS(), dir)
	if err != nil {
		return err
	}
	for _, e := range es {
		if err := s.root.Remove(rel(n, e.Name())); err != nil {
			return err
		}
	}
	return s.root.Remove(dir)
}

// Put publishes content as a new course and returns its number.
func (s *Store) Put(c Course, content *Content) (int, error) {
	c.Title = strings.TrimSpace(c.Title)
	if c.Title == "" || utf8.RuneCountInString(c.Title) > roadmaps.MaxTitleRunes {
		return 0, fmt.Errorf("%w: title must have 1 to %d characters", domain.ErrInvalidInput, roadmaps.MaxTitleRunes)
	}
	if _, _, err := content.check(); err != nil {
		return 0, err
	}
	b, err := json.Marshal(content)
	if err != nil {
		return 0, err
	}
	if len(b) > MaxBytes {
		return 0, fmt.Errorf("%w: %d bytes, the limit is %d", ErrTooLarge, len(b), MaxBytes)
	}
	c.Topics, c.Lessons, c.Sets = len(content.Topics), 0, 0
	for _, t := range content.Topics {
		if t.Lesson != nil {
			c.Lessons++
		}
		if t.Set != nil {
			c.Sets++
		}
	}
	c.Created, c.SHA256 = time.Now().UTC(), fsx.HashBytes(b)
	meta, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return 0, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.last++
	n := s.last
	err = s.root.WriteNew(rel(n, contentFile), b, 0o600)
	if err == nil {
		err = s.root.WriteNew(rel(n, courseFile), meta, 0o600)
	}
	if err != nil {
		if cerr := s.clear(n); cerr != nil && !errors.Is(cerr, fs.ErrNotExist) {
			slog.Warn("Removing a failed shared course failed", "course", n, "error", cerr) // the next start does it
		}
		return 0, err
	}
	return n, nil
}

func (s *Store) course(n int) (Course, error) {
	c := Course{N: n}
	b, err := s.root.ReadFile(rel(n, courseFile))
	if errors.Is(err, fs.ErrNotExist) {
		return c, fmt.Errorf("%w: shared course %d", domain.ErrNotFound, n)
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("%w: %v", ErrDamaged, err)
	}
	return c, nil
}

// List returns the shared courses, newest first. One that cannot be read is logged and skipped.
func (s *Store) List() ([]Course, error) {
	nums, err := s.numbers()
	if err != nil {
		return nil, err
	}
	var out []Course
	for _, n := range nums {
		c, err := s.course(n)
		if errors.Is(err, domain.ErrNotFound) { // being published or removed right now
			continue
		}
		if err != nil {
			slog.Warn("Reading a shared course failed", "course", n, "error", err)
			continue
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b Course) int { return cmp.Compare(b.N, a.N) })
	return out, nil
}

// Get returns course n with its content; domain.ErrNotFound when it is not (or no longer) shared.
func (s *Store) Get(n int) (Course, *Content, error) {
	c, err := s.course(n)
	if err != nil {
		return c, nil, err
	}
	b, err := s.root.ReadFile(rel(n, contentFile))
	if err != nil {
		if _, e := s.course(n); errors.Is(e, domain.ErrNotFound) { // removed in between
			return c, nil, e
		}
		return c, nil, fmt.Errorf("%w: %v", ErrDamaged, err)
	}
	var content Content
	if fsx.HashBytes(b) != c.SHA256 {
		return c, nil, fmt.Errorf("%w: content.json of course %d was changed", ErrDamaged, n)
	}
	if err := json.Unmarshal(b, &content); err != nil {
		return c, nil, fmt.Errorf("%w: %v", ErrDamaged, err)
	}
	return c, &content, nil
}

// Remove takes course n off the list; copies that users already added stay theirs.
func (s *Store) Remove(n int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.root.Remove(rel(n, courseFile)) // first: from here on it is an unfinished folder, whatever happens
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: shared course %d", domain.ErrNotFound, n)
	}
	if err != nil {
		return err
	}
	if err := s.clear(n); err != nil {
		slog.Warn("Removing the files of a shared course failed", "course", n, "error", err) // the next start does it
	}
	return nil
}
