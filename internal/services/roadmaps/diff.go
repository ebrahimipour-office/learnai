package roadmaps

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"sync/atomic"

	"learninghub/internal/fsx"
	"learninghub/internal/roadmap"
)

// DiffItem is one row of the re-import report.
type DiffItem struct {
	Key, Title string
	OldTitle   string // Changed: the recorded title when it differs
	Restored   bool   // Changed: the topic was archived and comes back
	Guess      string // New: title of a similar disappeared topic (RK8)
	GuessKey   string // New: stable key of that topic; the preview offers linking the two (T11.2)
	Linked     bool   // New: the link box is ticked in the submitted form; set by the preview page only
}

// Diff compares the kept topics of a re-import draft with the roadmap's recorded topics (R2.5).
// Gone topics are archived on confirm, never deleted.
type Diff struct {
	New, Changed, Gone []DiffItem
	Same               int
	GuessSkipped       bool // too many new × gone pairs to guess within the time budget
	// DupTitles: titles of new or gone topics that share their title with a kept sibling. Duplicate
	// titles get keys by position (#2, #3), so inserting or removing one shifts history onto
	// another heading (T13.13). shortcut: only a preview warning, changing the key needs a migration.
	DupTitles []string
}

// oldTopic is a recorded roadmap topic (origin 'roadmap'; suggested topics are never touched by re-import).
type oldTopic struct {
	ID                    int64
	Key, Title, TitleNorm string
	Outline, State        string
	Dir, SourceSHA        string        // dir_name; source_sha256 ("" = no source.md yet)
	SourceFile            sql.NullInt64 // source_file_id
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func recordedTopics(ctx context.Context, q querier, roadmapID int64) ([]oldTopic, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, stable_key, title, title_norm, COALESCE(outline, ''), state,
		dir_name, COALESCE(source_sha256, ''), source_file_id FROM topics WHERE roadmap_id = ? AND origin = 'roadmap' ORDER BY ord, id`, roadmapID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []oldTopic
	for rows.Next() {
		var o oldTopic
		if err := rows.Scan(&o.ID, &o.Key, &o.Title, &o.TitleNorm, &o.Outline, &o.State, &o.Dir, &o.SourceSHA, &o.SourceFile); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// Diff reports what confirming d would change; nil for a draft that imports a new roadmap.
func (s *Service) Diff(ctx context.Context, d *Draft) (*Diff, error) {
	if d.RoadmapID == 0 {
		return nil, nil
	}
	old, err := recordedTopics(ctx, s.db.Reader(), d.RoadmapID)
	if err != nil {
		return nil, err
	}
	// The diff only changes with the content, the selection or the recorded topics: cache it in
	// import_drafts.diff so a checkbox toggle re-renders without Parse + Levenshtein (T13.11).
	choice, err := json.Marshal(d.Choice)
	if err != nil {
		return nil, err
	}
	oldJSON, err := json.Marshal(old)
	if err != nil {
		return nil, err
	}
	key := fsx.HashBytes([]byte(fsx.HashBytes(d.Content) + fsx.HashBytes(choice) + fsx.HashBytes(oldJSON)))
	var raw sql.NullString
	if err := s.db.Reader().QueryRowContext(ctx, `SELECT diff FROM import_drafts WHERE id = ?`, d.ID).Scan(&raw); err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	var c cachedDiff
	if raw.Valid && json.Unmarshal([]byte(raw.String), &c) == nil && c.V == diffCacheV && c.Key == key && c.Diff != nil {
		return c.Diff, nil
	}
	sel, err := d.Preview(d.Choice)
	if err != nil {
		return nil, err
	}
	diff := diffTopics(KeptTopics(sel, d.Choice.Excluded), old)
	if b, err := json.Marshal(cachedDiff{V: diffCacheV, Key: key, Diff: diff}); err == nil {
		if _, err := s.db.Writer().ExecContext(ctx, `UPDATE import_drafts SET diff = ? WHERE id = ?`, string(b), d.ID); err != nil {
			slog.Warn("caching draft diff", "draft", d.ID, "error", err) // only a cache: the preview still works
		}
	}
	return diff, nil
}

// diffCacheV changes whenever Diff gains fields, so caches from older builds are recomputed
// (v1: DupTitles, T13.13).
const diffCacheV = 1

// cachedDiff is import_drafts.diff: the diff and the hash of everything it was computed from.
type cachedDiff struct {
	V    int // diffCacheV when written; older entries are recomputed
	Key  string
	Diff *Diff
}

// diffTopics matches by stable key. Already-archived topics that stay absent are not reported.
func diffTopics(kept []roadmap.Topic, old []oldTopic) *Diff {
	diffRuns.Add(1)
	d := &Diff{}
	byKey := make(map[string]oldTopic, len(old))
	for _, o := range old {
		byKey[o.Key] = o
	}
	type sib struct {
		parent, group int
		norm          string
	}
	sibs := map[sib]int{}
	keptNorm := map[string]bool{}
	for _, t := range kept {
		n := roadmap.Normalize(t.Title)
		sibs[sib{t.Parent, t.Group, n}]++
		keptNorm[n] = true
	}
	dup := map[string]bool{}
	addDup := func(title string) {
		if !dup[title] {
			dup[title] = true
			d.DupTitles = append(d.DupTitles, title)
		}
	}
	seen := map[string]bool{}
	for _, t := range kept {
		o, ok := byKey[t.StableKey]
		if !ok && t.LegacyKey != "" && t.LegacyKey != t.StableKey {
			o, ok = byKey[t.LegacyKey]
		}
		if ok {
			seen[o.Key] = true
		} else {
			seen[t.StableKey] = true
		}
		switch {
		case !ok:
			d.New = append(d.New, DiffItem{Key: t.StableKey, Title: t.Title})
			if sibs[sib{t.Parent, t.Group, roadmap.Normalize(t.Title)}] > 1 {
				addDup(t.Title)
			}
		case o.State == "archived" || o.Title != t.Title || o.Outline != t.Outline:
			it := DiffItem{Key: t.StableKey, Title: t.Title, Restored: o.State == "archived"}
			if o.Title != t.Title {
				it.OldTitle = o.Title
			}
			d.Changed = append(d.Changed, it)
		default:
			d.Same++
		}
	}
	var gone []oldTopic
	for _, o := range old {
		if !seen[o.Key] && o.State == "active" {
			gone = append(gone, o)
			d.Gone = append(d.Gone, DiffItem{Key: o.Key, Title: o.Title})
			if keptNorm[o.TitleNorm] {
				addDup(o.Title)
			}
		}
	}
	if len(d.New)*len(gone) > guessMaxPairs {
		d.GuessSkipped = len(gone) > 0
		return d
	}
	goneRunes := make([][]rune, len(gone))
	for i, o := range gone {
		goneRunes[i] = capRunes(o.TitleNorm)
	}
	for i := range d.New {
		d.New[i].Guess, d.New[i].GuessKey = guess(capRunes(roadmap.Normalize(d.New[i].Title)), gone, goneRunes)
	}
	return d
}

// diffRuns counts diffTopics calls, for the cache test.
var diffRuns atomic.Int64

// guessMin is the similarity a disappeared title needs to be offered as "probably the same topic".
const guessMin = 0.6

// Guess bounds (CR-17): beyond guessMaxPairs the preview shows a note instead of guesses.
const (
	guessMaxPairs = 40_000
	guessMaxRunes = 200
)

func capRunes(s string) []rune {
	r := []rune(s)
	return r[:min(len(r), guessMaxRunes)]
}

// guess returns the most similar gone title and key. A renamed group keeps title_norm equal (similarity 1).
func guess(norm []rune, gone []oldTopic, goneRunes [][]rune) (string, string) {
	best, bestKey, bestSim := "", "", guessMin
	for i, o := range gone {
		// Distance >= length gap, so similarity <= shorter/longer: skip pairs that cannot win.
		lo, hi := min(len(norm), len(goneRunes[i])), max(len(norm), len(goneRunes[i]))
		if hi > 0 && float64(lo)/float64(hi) < bestSim {
			continue
		}
		if s := similarity(norm, goneRunes[i]); s >= bestSim {
			best, bestKey, bestSim = o.Title, o.Key, s
		}
	}
	return best, bestKey
}

// similarity is 1 - Levenshtein distance / longer length, over runes.
func similarity(ra, rb []rune) float64 {
	n := max(len(ra), len(rb))
	if n == 0 {
		return 1
	}
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return 1 - float64(prev[len(rb)])/float64(n)
}

// KeptTopics drops the topics the user unticked. Parent is re-pointed into the returned slice: an
// unticked parent is skipped like an unselected heading, so its child hangs from the next kept one up.
func KeptTopics(sel *roadmap.Selection, excludedKeys []string) []roadmap.Topic {
	excluded := map[string]bool{}
	for _, k := range excludedKeys {
		excluded[k] = true
	}
	var kept []roadmap.Topic
	at := make([]int, len(sel.Topics)) // sel index -> kept index, -1 when unticked
	for i, t := range sel.Topics {
		at[i] = -1
		if excluded[t.StableKey] {
			continue
		}
		p := t.Parent
		for p >= 0 && at[p] < 0 { // parents precede children, so at[p] is already set
			p = sel.Topics[p].Parent
		}
		if p >= 0 {
			p = at[p]
		}
		t.Parent = p
		at[i] = len(kept)
		kept = append(kept, t)
	}
	return kept
}

// Similarity compares two titles the way the re-import guess does (normalized, capped, 0..1).
func Similarity(a, b string) float64 {
	return similarity(capRunes(roadmap.Normalize(a)), capRunes(roadmap.Normalize(b)))
}
