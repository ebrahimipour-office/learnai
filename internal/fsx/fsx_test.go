package fsx_test

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"learninghub/internal/fsx"
)

func TestPathValidation(t *testing.T) {
	tests := []struct {
		name    string
		path    string
		wantErr bool
	}{
		{"valid simple", "topics/01-intro/lesson.md", false},
		{"valid nested", "roadmaps/backend/rev-001.md", false},
		{"empty path", "", true},
		{"escapes with dot dot", "../foo/bar.txt", true},
		{"middle dot dot", "topics/../../secret.txt", true},
		{"absolute unix", "/etc/passwd", true},
		{"drive letter windows", "C:/Windows/System32", true},
		{"ntfs alternate data stream", "file.txt:hidden", true},
		{"backslash not allowed", `topics\01\lesson.md`, true},
		{"windows reserved name CON", "topics/CON/file.txt", true},
		{"windows reserved name file NUL.txt", "topics/NUL.txt", true},
		{"windows reserved name COM1", "COM1", true},
		{"windows reserved lowercase aux.go", "topics/aux.go", true},
		{"ends with dot", "topics/folder./file.txt", true},
		{"ends with space", "topics/folder /file.txt", true},
		{"path too long", strings.Repeat("a", 225), true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := fsx.ValidateRelPath(tt.path)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidateRelPath(%q) error = %v, wantErr %v", tt.path, err, tt.wantErr)
			}
		})
	}
}

func TestSanitizeSlug(t *testing.T) {
	tests := []struct {
		input   string
		want    string
		wantErr bool
	}{
		{"Hello World", "hello-world", false},
		{"HTTP & Networking (v2)", "http-networking-v2", false},
		{"مبانی برنامه نویسی", "مبانی-برنامه-نویسی", false},
		{"CON", "", true},      // Windows reserved
		{"nul", "", true},      // Windows reserved
		{"COM3.txt", "", true}, // Windows reserved
		{"", "", true},
		{"---", "", true},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, err := fsx.SanitizeSlug(tt.input)
			if (err != nil) != tt.wantErr {
				t.Fatalf("SanitizeSlug(%q) error = %v, wantErr %v", tt.input, err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Errorf("SanitizeSlug(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestValidateExtension(t *testing.T) {
	// Forbidden executable extensions
	forbidden := []string{".exe", ".bat", ".cmd", ".ps1", ".lnk", ".vbs", ".msi", ".scr"}
	for _, ext := range forbidden {
		if err := fsx.ValidateExtension(ext, fsx.DefaultAllowedExtensions); err == nil {
			t.Errorf("ValidateExtension should reject dangerous extension %s", ext)
		}
	}

	// Allowed extensions
	allowed := []string{".go", ".py", ".ts", ".js", ".sql", ".md"}
	for _, ext := range allowed {
		if err := fsx.ValidateExtension(ext, fsx.DefaultAllowedExtensions); err != nil {
			t.Errorf("ValidateExtension should accept %s, got: %v", ext, err)
		}
	}

	// Unknown extension
	if err := fsx.ValidateExtension(".unknownext", fsx.DefaultAllowedExtensions); err == nil {
		t.Errorf("ValidateExtension should reject extension not in allowed list")
	}
}

func TestRoot_WriteNew_Immutability(t *testing.T) {
	tempDir := t.TempDir()

	root, err := fsx.OpenRoot(tempDir)
	if err != nil {
		t.Fatalf("OpenRoot failed: %v", err)
	}
	defer root.Close()

	relPath := "answers/v1/q01-hello.go"
	originalContent := []byte("package main\n\nfunc main() {}\n")

	// 1. First WriteNew should succeed
	if err := root.WriteNew(relPath, originalContent, 0644); err != nil {
		t.Fatalf("WriteNew first call failed: %v", err)
	}

	// 2. Second WriteNew with same path MUST fail with ErrFileExists
	newContent := []byte("MALICIOUS OVERWRITE ATTEMPT")
	err = root.WriteNew(relPath, newContent, 0644)
	if !errors.Is(err, fsx.ErrFileExists) {
		t.Fatalf("WriteNew second call expected ErrFileExists, got: %v", err)
	}

	// 3. Verify original content is completely intact
	readBack, err := root.ReadFile(relPath)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	if string(readBack) != string(originalContent) {
		t.Fatalf("Original content was modified! got: %s, want: %s", string(readBack), string(originalContent))
	}
}

func TestRoot_WriteAtomic(t *testing.T) {
	tempDir := t.TempDir()

	root, err := fsx.OpenRoot(tempDir)
	if err != nil {
		t.Fatalf("OpenRoot failed: %v", err)
	}
	defer root.Close()

	relPath := "lesson/lesson.md"
	v1 := []byte("# Version 1")
	v2 := []byte("# Version 2 Updated")

	if err := root.WriteAtomic(relPath, v1, 0644); err != nil {
		t.Fatalf("WriteAtomic v1 failed: %v", err)
	}

	if err := root.WriteAtomic(relPath, v2, 0644); err != nil {
		t.Fatalf("WriteAtomic v2 failed: %v", err)
	}

	read, err := root.ReadFile(relPath)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	if string(read) != string(v2) {
		t.Errorf("WriteAtomic read = %s, want %s", string(read), string(v2))
	}
}

func TestAnswerTemplate_GenerationAndExtraction(t *testing.T) {
	stableKey := "a1b2c3d4e5f60718"
	setVersion := 1
	exID := "q01"
	title := "Write a simple HTTP handler"
	starter := "func helloHandler(w http.ResponseWriter, r *http.Request) {\n\t// TODO\n}"

	tpl := fsx.GenerateAnswerTemplate(stableKey, setVersion, exID, title, ".go", starter)
	tplStr := string(tpl)

	if !strings.Contains(tplStr, "@hub:topic="+stableKey) {
		t.Errorf("Template missing @hub topic tag")
	}
	if !strings.Contains(tplStr, fsx.AnswerMarker) {
		t.Errorf("Template missing answer marker")
	}
	if !strings.Contains(tplStr, starter) {
		t.Errorf("Template missing starter code")
	}

	// Test student answering below the marker
	studentCode := "fmt.Fprintf(w, \"Hello World\")"
	fileWithStudentAnswer := tplStr + "\n" + studentCode

	extracted := fsx.ExtractAnswerContent([]byte(fileWithStudentAnswer))
	if !strings.Contains(extracted, studentCode) {
		t.Errorf("ExtractAnswerContent failed to extract student code, got: %s", extracted)
	}

	// CR-I11: an exercise title containing the AnswerMarker on line 2 must not fool extraction.
	titleWithMarker := "Fix " + fsx.AnswerMarker + " bug"
	trickyTpl := fsx.GenerateAnswerTemplate(stableKey, setVersion, exID, titleWithMarker, ".go", starter)
	trickyFile := string(trickyTpl) + "\n" + studentCode
	trickyExtracted := fsx.ExtractAnswerContent([]byte(trickyFile))
	if !strings.Contains(trickyExtracted, studentCode) {
		t.Errorf("ExtractAnswerContent failed when title has marker, got: %s", trickyExtracted)
	}
	if strings.Contains(trickyExtracted, fsx.AnswerMarker) {
		t.Errorf("ExtractAnswerContent included header text, got: %s", trickyExtracted)
	}
}

func TestHashing(t *testing.T) {
	data := "hello world"
	// known SHA-256 for "hello world"
	expected := "b94d27b9934d3e08a52e52d7da7dabfac484efe37a5380ee9088f7ace2efcde9"

	if got := fsx.HashString(data); got != expected {
		t.Errorf("HashString(%q) = %q, want %q", data, got, expected)
	}

	tempDir := t.TempDir()
	root, err := fsx.OpenRoot(tempDir)
	if err != nil {
		t.Fatalf("OpenRoot failed: %v", err)
	}
	defer root.Close()

	if err := root.WriteNew("test.txt", []byte(data), 0644); err != nil {
		t.Fatalf("WriteNew failed: %v", err)
	}

	hash, size, err := root.HashFile("test.txt")
	if err != nil {
		t.Fatalf("HashFile failed: %v", err)
	}
	if hash != expected || size != int64(len(data)) {
		t.Errorf("HashFile = (%q, %d), want (%q, %d)", hash, size, expected, len(data))
	}
}

func TestRoot_PathTraversalBlocked(t *testing.T) {
	tempDir := t.TempDir()
	root, err := fsx.OpenRoot(tempDir)
	if err != nil {
		t.Fatalf("OpenRoot failed: %v", err)
	}
	defer root.Close()

	// Try reading outside baseDir
	outsideFile := filepath.Join(tempDir, "..", "secret.txt")
	_ = os.WriteFile(outsideFile, []byte("secret"), 0644)
	defer os.Remove(outsideFile)

	_, err = root.ReadFile("../secret.txt")
	if err == nil {
		t.Fatalf("Expected error when attempting path traversal, got nil")
	}
}

func TestAnswerTemplate_EncodingAndCommentStyle(t *testing.T) {
	want := map[string]string{".go": "// ", ".py": "# ", ".sql": "-- ", ".md": "<!-- ", ".sh": "# "}
	for _, ext := range fsx.DefaultAllowedExtensions {
		tpl := fsx.GenerateAnswerTemplate("k", 1, "q01", "t --> x", ext, "\uFEFFa\r\nb\rc")
		s := string(tpl)
		if strings.HasPrefix(s, "\uFEFF") || strings.Contains(s, "\uFEFF") || strings.Contains(s, "\r") {
			t.Errorf("%s: BOM or CR in template %q", ext, s)
		}
		if !strings.HasSuffix(s, "a\nb\nc\n") {
			t.Errorf("%s: starter not normalized: %q", ext, s)
		}
		if p, ok := want[ext]; ok && !strings.HasPrefix(s, p+"@hub:topic=k,set=v1,ex=q01") {
			t.Errorf("%s: header %q", ext, strings.SplitN(s, "\n", 2)[0])
		}
		if ext == ".md" && strings.Count(s, "-->") != 4 {
			t.Errorf(".md: title closed the comment early: %q", s)
		}
	}
}

func TestReservedNames(t *testing.T) {
	for _, name := range []string{"con", "CONIN$", "conout$.txt", "com0", "LPT0", "com¹", "lpt³.md", "nul.tar.gz"} {
		if err := fsx.ValidateSegment(name); !errors.Is(err, fsx.ErrReservedName) {
			t.Errorf("ValidateSegment(%q) = %v, want ErrReservedName", name, err)
		}
	}
	for _, name := range []string{"console", "com10", "lpt", "conin"} {
		if err := fsx.ValidateSegment(name); err != nil {
			t.Errorf("ValidateSegment(%q) = %v, want nil", name, err)
		}
	}
}

// CR-07: WriteNew via temp file + hard link (crash-safe never-overwrite)
func TestWriteNew_PartialWriteFailureRemovesTempAndLeavesTargetAbsent(t *testing.T) {
	tempDir := t.TempDir()
	root, err := fsx.OpenRoot(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	// Inject a failure that writes half the bytes then returns an error
	cleanup := fsx.SetWriteSyncHookForTest(func(f *os.File, data []byte) error {
		_, _ = f.Write(data[:len(data)/2])
		return errors.New("simulated crash during write")
	})
	defer cleanup()

	relPath := "protected/doc.md"
	err = root.WriteNew(relPath, []byte("complete important content"), 0644)
	if err == nil {
		t.Fatal("expected WriteNew to fail when writer fails")
	}

	// Final target must be completely absent
	if root.Exists(relPath) {
		t.Errorf("target %s must not exist after failed write", relPath)
	}

	// No temporary files must remain
	entries, err := os.ReadDir(filepath.Join(tempDir, "protected"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, e := range entries {
		t.Errorf("unexpected file left behind after write failure: %s", e.Name())
	}
}

func TestWriteNew_ConcurrentWritesOnlyOneWins(t *testing.T) {
	tempDir := t.TempDir()
	root, err := fsx.OpenRoot(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	relPath := "shared/single.txt"
	const concurrency = 20
	type result struct {
		id  int
		err error
	}
	results := make(chan result, concurrency)

	for i := 0; i < concurrency; i++ {
		go func(id int) {
			data := []byte(fmt.Sprintf("winner-%02d", id))
			err := root.WriteNew(relPath, data, 0644)
			results <- result{id: id, err: err}
		}(i)
	}

	var wins int
	var errExistsCount int
	var winnerID int
	for i := 0; i < concurrency; i++ {
		res := <-results
		if res.err == nil {
			wins++
			winnerID = res.id
		} else if errors.Is(res.err, fsx.ErrFileExists) {
			errExistsCount++
		} else {
			t.Errorf("unexpected error from goroutine %d: %v", res.id, res.err)
		}
	}

	if wins != 1 {
		t.Fatalf("expected exactly 1 winner, got %d", wins)
	}
	if errExistsCount != concurrency-1 {
		t.Fatalf("expected %d ErrFileExists, got %d", concurrency-1, errExistsCount)
	}

	// Verify target file content exactly matches the winning goroutine
	content, err := root.ReadFile(relPath)
	if err != nil {
		t.Fatal(err)
	}
	wantContent := fmt.Sprintf("winner-%02d", winnerID)
	if string(content) != wantContent {
		t.Errorf("target content mismatch: got %q, want %q", string(content), wantContent)
	}

	// Verify no temporary files remain in directory
	entries, err := os.ReadDir(filepath.Join(tempDir, "shared"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "single.txt" {
		t.Errorf("unexpected entries in directory: %v", entries)
	}
}

// CR-10: Refuse in-root symlinks under .app/ and restrict Root.RemoveAll
func TestRoot_RemoveAll_Restricted(t *testing.T) {
	tempDir := t.TempDir()
	root, err := fsx.OpenRoot(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	// Paths that must be refused
	restrictedPaths := []string{
		"topics",
		"topics/01-intro",
		"roadmaps",
		"roadmaps/backend",
		"app.db",
		".app",
		".app/work",
		".app/staging",
		".app/logs",
	}

	for _, p := range restrictedPaths {
		err := root.RemoveAll(p)
		if !errors.Is(err, fsx.ErrRemoveAllRestricted) {
			t.Errorf("RemoveAll(%q) expected ErrRemoveAllRestricted, got: %v", p, err)
		}
	}

	// Allowed scratch paths under .app/work/, .app/staging/, .app/logs/
	allowedPaths := []string{
		".app/work/1",
		".app/staging/1",
		".app/logs/jobs/1",
	}

	for _, p := range allowedPaths {
		if err := root.MkdirAll(p, 0755); err != nil {
			t.Fatalf("MkdirAll(%q) failed: %v", p, err)
		}
		if !root.Exists(p) {
			t.Fatalf("path %q does not exist after MkdirAll", p)
		}
		if err := root.RemoveAll(p); err != nil {
			t.Errorf("RemoveAll(%q) failed on allowed scratch path: %v", p, err)
		}
		if root.Exists(p) {
			t.Errorf("path %q still exists after RemoveAll", p)
		}
	}
}

func createSymlinkOrJunction(t *testing.T, target, link string) {
	t.Helper()
	err := os.Symlink(target, link)
	if err == nil {
		return
	}
	if runtime.GOOS == "windows" {
		cmd := exec.Command("cmd", "/c", "mklink", "/J", link, target)
		if out, jerr := cmd.CombinedOutput(); jerr == nil {
			return
		} else {
			t.Skipf("cannot create symlink or junction: %v / %s", err, string(out))
		}
	}
	t.Skipf("symlinks not supported: %v", err)
}

func TestRoot_EnsureRealDir_Symlink(t *testing.T) {
	tempDir := t.TempDir()
	root, err := fsx.OpenRoot(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	// 1. Normal real directory passes
	if err := root.MkdirAll(".app/work/7", 0755); err != nil {
		t.Fatal(err)
	}
	if err := root.EnsureRealDir(".app/work/7"); err != nil {
		t.Errorf("EnsureRealDir on real dir failed: %v", err)
	}

	// 2. Non-existent sub-path under real directory passes
	if err := root.EnsureRealDir(".app/work/7/inputs/nested"); err != nil {
		t.Errorf("EnsureRealDir on non-existent sub-path failed: %v", err)
	}

	// 3. Symlink / junction to a directory is refused
	targetDir := filepath.Join(tempDir, "topics")
	if err := os.MkdirAll(targetDir, 0755); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(tempDir, ".app", "symwork")
	createSymlinkOrJunction(t, targetDir, linkPath)

	err = root.EnsureRealDir(".app/symwork/7")
	if !errors.Is(err, fsx.ErrSymlinkNotAllowed) {
		t.Errorf("EnsureRealDir through symlink expected ErrSymlinkNotAllowed, got: %v", err)
	}

	// 4. MkdirAll through symlink is refused
	err = root.MkdirAll(".app/symwork/7/inputs", 0755)
	if !errors.Is(err, fsx.ErrSymlinkNotAllowed) {
		t.Errorf("MkdirAll through symlink expected ErrSymlinkNotAllowed, got: %v", err)
	}

	// 5. Regular file instead of directory is refused
	if err := root.WriteNew(".app/work/file.txt", []byte("file"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := root.EnsureRealDir(".app/work/file.txt/sub"); err == nil {
		t.Errorf("EnsureRealDir through file expected error, got nil")
	}
}

func TestWritesSyncParentDir(t *testing.T) {
	root, err := fsx.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var got []string
	defer fsx.SetSyncDirSpyForTest(func(dir string) { got = append(got, dir) })()
	if err := root.WriteNew("a/new.txt", []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteAtomic("b/atomic.txt", []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, " ") != "a . b ." {
		t.Fatalf("synced dirs = %v, want [a . b .]", got)
	}
}

// T13.4: every directory MkdirAll creates is fsynced in its parent, up to the first one that existed.
func TestWriteNewSyncsEveryNewDir(t *testing.T) {
	root, err := fsx.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.MkdirAll("x", 0o755); err != nil {
		t.Fatal(err)
	}
	var got []string
	defer fsx.SetSyncDirSpyForTest(func(dir string) { got = append(got, dir) })()
	if err := root.WriteNew("a/b/c/f.txt", []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteNew("x/y/g.txt", []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteNew("x/h.txt", []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if want := "a/b/c a/b a . x/y x x"; strings.Join(got, " ") != want {
		t.Fatalf("synced dirs = %v, want %s", got, want)
	}
}

// T13.11: deferred writes fsync each shared folder once, only when SyncDirs runs.
func TestWriteNewDeferredSyncsEachDirOnce(t *testing.T) {
	root, err := fsx.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var got []string
	defer fsx.SetSyncDirSpyForTest(func(dir string) { got = append(got, dir) })()
	pending := fsx.DirSyncs{}
	for _, rel := range []string{"t/a/f.md", "t/b/f.md", "t/b/g.md"} {
		if err := root.WriteNewDeferred(rel, []byte("x"), 0o644, pending); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 0 {
		t.Fatalf("synced before SyncDirs: %v", got)
	}
	root.SyncDirs(pending)
	slices.Sort(got)
	if want := ". t t/a t/b"; strings.Join(got, " ") != want {
		t.Fatalf("synced dirs = %v, want %s", got, want)
	}
}

func TestIsTempName(t *testing.T) {
	for name, want := range map[string]bool{
		".a.md.tmp-0123456789abcdef": true,
		".tmp-a.md-0123456789abcdef": true,
		".tmp-notes":                 false,
		"a.md":                       false,
		".a.md.tmp-0123":             false,
	} {
		if fsx.IsTempName(name) != want {
			t.Errorf("IsTempName(%q) = %v, want %v", name, !want, want)
		}
	}
}

func TestIsBatchShim(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"claude.cmd", true},
		{"codex.bat", true},
		{"CLAUDE.CMD", true},
		{"CODEX.BAT", true},
		{"C:\\npm\\claude.cmd", true},
		{"/usr/local/bin/claude.bat", true},
		{"claude.exe", false},
		{"claude", false},
		{"codex.sh", false},
		{"claude.cmd.bak", false},
		{"cmd", false},
		{"bat", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := fsx.IsBatchShim(tc.path); got != tc.want {
			t.Errorf("IsBatchShim(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

// T25.4: a folder below the root reads its own files and nothing outside it.
func TestRoot_OpenDir(t *testing.T) {
	base := t.TempDir()
	os.MkdirAll(filepath.Join(base, "a", "b"), 0o700)
	os.WriteFile(filepath.Join(base, "a", "b", "f.txt"), []byte("x"), 0o600)
	os.WriteFile(filepath.Join(base, "a", "secret.txt"), []byte("x"), 0o600)
	r, err := fsx.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	d, err := r.OpenDir("a/b")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	f, err := d.Open("f.txt")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	for _, p := range []string{"../secret.txt", "none.txt", filepath.ToSlash(base) + "/a/secret.txt", ""} {
		if f, err := d.Open(p); err == nil {
			f.Close()
			t.Errorf("opened %q", p)
		}
	}
	for _, p := range []string{"..", "none", "a/../.."} {
		if d, err := r.OpenDir(p); err == nil {
			d.Close()
			t.Errorf("opened folder %q", p)
		}
	}
}
