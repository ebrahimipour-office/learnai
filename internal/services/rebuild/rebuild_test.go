package rebuild_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"learninghub/internal/fsx"
	"learninghub/internal/roadmap"
	"learninghub/internal/schema"
	"learninghub/internal/services/lessons"
	"learninghub/internal/services/rebuild"
	"learninghub/internal/store"
	"learninghub/internal/viz"
)

const roadmapMD = "# Go\n\n## Basics\n\n### Variables\n\n### HTTP\n\n### Channels\n"

func keyOf(t *testing.T, title string) string {
	sel, err := roadmap.Select(roadmap.Parse([]byte(roadmapMD)), roadmap.Rule{Kind: roadmap.RuleDeepest})
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range sel.Topics {
		if x.Title == title {
			return x.StableKey
		}
	}
	t.Fatalf("no topic %q", title)
	return ""
}

func snapshot(t *testing.T, dir string) map[string]string {
	out := map[string]string{}
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.HasPrefix(d.Name(), "app.db") {
			b, _ := os.ReadFile(p)
			out[p] = fsx.HashBytes(b)
		}
		return nil
	})
	return out
}

func TestRebuildFromFiles(t *testing.T) {
	base := t.TempDir()
	key := keyOf(t, "HTTP")
	q02 := string(fsx.GenerateAnswerTemplate(key, 1, "q02", "Two", ".md", ""))
	q01 := string(fsx.GenerateAnswerTemplate(key, 1, "q01", "One", ".go", "package main\n")) + "func main() {}\n"
	manifest := fmt.Sprintf(`{"schema_version":1,"topic":{"stable_key":%q,"title":"HTTP"},
		"set":{"version":1,"rubric_version":1,"created_at":"2026-11-01T10:00:00Z","generator":{"adapter":"agy","model":"m1","skill":"exercises","skill_version":"1"}},
		"exercises":[
		 {"id":"q01","order":1,"title":"One","type":"coding","difficulty":"easy","weight":1,"answer":{"slug":"one","ext":".go","file_name":"q01-one.go"}},
		 {"id":"q02","order":2,"title":"Two","type":"conceptual","difficulty":"medium","weight":3,"answer":{"slug":"two","ext":".md","file_name":"q02-two.md"},
		  "external_knowledge":[{"topic":"TLS","note":"n"}]}]}`, key)
	result := fmt.Sprintf(`{"schema_version":1,"topic":{"stable_key":%q,"title":"HTTP"},"set_version":1,"attempt_no":1,"mode":"full",
		"rubric_version":1,"started_at":"2026-11-02T10:00:00Z","finished_at":"2026-11-02T10:05:00Z",
		"evaluator":{"adapter":"agy","model":"m1","skill":"evaluate","skill_version":"2"},
		"items":[
		 {"exercise_id":"q01","weight":1,"status":"evaluated","score":80,"answer_sha256":%q,"report_file":"q01-report.md",
		  "criteria_scores":[{"criterion_id":"c1","awarded":8,"max":10}],"error_types":["style"]},
		 {"exercise_id":"q02","weight":3,"status":"unanswered","score":0}],
		"aggregate":{"weighted_score":20,"answered_count":1,"total_count":2,"partial":true,
		 "formula":"sum(weight_i*score_i)/sum(weight_i); unanswered=0","computed_by":"app"}}`, key, fsx.HashString(q01))
	if err := schema.ValidateManifest([]byte(manifest)); err != nil {
		t.Fatal(err)
	}
	if err := schema.ValidateResult([]byte(result)); err != nil {
		t.Fatal(err)
	}
	spec, err := os.ReadFile("../../viz/testdata/goroutine.json")
	if err != nil {
		t.Fatal(err)
	}
	pic, err := viz.New(viz.KindDiagram, spec)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"roadmaps/go/rev-001.md":                            roadmapMD,
		"topics/02-http/source.md":                          "### HTTP\n\n",
		"topics/02-http/source-history/source.0001.md":      "old\n",
		"topics/02-http/lesson/lesson.md":                   "# HTTP v2\n",
		"topics/02-http/lesson/history/lesson.0001.md":      "# HTTP v1\n\n" + pic.Fence(),
		"topics/02-http/exercises/v1/exercises.md":          "## [q01] One\n\n## [q02] Two\n",
		"topics/02-http/exercises/v1/manifest.json":         manifest,
		"topics/02-http/.internal/rubric-v1.json":           "{}",
		"topics/02-http/answers/v1/q01-one.go":              q01,
		"topics/02-http/answers/v1/q02-two.md":              q02,
		"topics/02-http/reports/v1/attempt-1/result.json":   result,
		"topics/02-http/reports/v1/attempt-1/summary.md":    "summary\n",
		"topics/02-http/reports/v1/attempt-1/q01-report.md": "report\n",
		"topics/01-variables/lesson/lesson.md":              "# Variables\n\n" + pic.Fence() + "\n```lh-diagram\nbroken\n```\n",
		"topics/07-orphan/lesson/lesson.md":                 "# Orphan\n",
	}
	for rel, body := range files {
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	before := snapshot(t, base)

	db, err := store.Open(filepath.Join(base, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root, err := fsx.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	ctx := context.Background()

	rep, err := rebuild.Run(ctx, db, root)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Roadmaps != 1 || rep.Topics != 4 || rep.Lessons != 4 || rep.Sets != 1 || rep.Attempts != 1 || rep.Files != 14 || len(rep.Warnings) != 2 { // the orphan, and no rev-001.choice.json (legacy: deepest)
		t.Errorf("report = %+v", rep)
	}

	// Files are read only.
	after := snapshot(t, base)
	if len(after) != len(before) {
		t.Errorf("file set changed: %d -> %d", len(before), len(after))
	}
	for p, h := range before {
		if after[p] != h {
			t.Errorf("%s changed", p)
		}
	}

	want := map[string]string{
		"01-variables": "roadmap active content_ready",
		"02-http":      "roadmap active evaluated",
		"07-orphan":    "suggested active content_ready",
		"08-channels":  "roadmap active created", // no folder yet: numbered after the highest existing one
	}
	rows, err := db.Writer().Query(`SELECT dir_name, origin, state, status, stable_key FROM topics`)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for rows.Next() {
		var dir, origin, state, st, k string
		rows.Scan(&dir, &origin, &state, &st, &k)
		got[dir] = origin + " " + state + " " + st
		if dir == "02-http" && k != key {
			t.Errorf("http stable_key = %s", k)
		}
	}
	rows.Close()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("topics = %v, want %v", got, want)
	}

	// Scores and attempts match result.json.
	var score float64
	var answered, total, partial int
	var mode string
	db.Writer().QueryRow(`SELECT topic_score, answered_count, total_count, is_partial, mode FROM attempts WHERE attempt_no = 1`).
		Scan(&score, &answered, &total, &partial, &mode)
	if score != 20 || answered != 1 || total != 2 || partial != 1 || mode != "full" {
		t.Errorf("attempt = %v %d %d %d %s", score, answered, total, partial, mode)
	}
	var items, reports int
	var q01Score int
	var et string
	db.Writer().QueryRow(`SELECT COUNT(*), COUNT(report_file) FROM attempt_items`).Scan(&items, &reports)
	db.Writer().QueryRow(`SELECT i.score, i.error_types FROM attempt_items i JOIN exercises x ON x.id = i.exercise_id WHERE x.ex_id = 'q01'`).
		Scan(&q01Score, &et)
	if items != 2 || reports != 1 || q01Score != 80 || et != `["style"]` {
		t.Errorf("items %d reports %d q01 %d %s", items, reports, q01Score, et)
	}
	var cur, hist int
	db.Writer().QueryRow(`SELECT version FROM lesson_versions l JOIN topics t ON t.id = l.topic_id WHERE t.dir_name = '02-http' AND is_current = 1`).Scan(&cur)
	db.Writer().QueryRow(`SELECT COUNT(*) FROM lesson_versions WHERE is_current = 0`).Scan(&hist)
	if cur != 2 || hist != 1 {
		t.Errorf("lesson current v%d, history %d", cur, hist)
	}
	// T9.15: rebuild fills the search text from the current lesson, not its history.
	var fts []string
	rows, _ = db.Writer().Query(`SELECT body FROM lesson_fts ORDER BY body`)
	for rows.Next() {
		var b string
		rows.Scan(&b)
		fts = append(fts, b)
	}
	rows.Close()
	if strings.Join(fts, "|") != "#httpv2|#orphan|#variables"+lessons.SearchFold(pic.Plain()) {
		t.Errorf("lesson_fts = %q", fts)
	}
	// T27.3: pictures of every version, history too; a broken one is left out.
	var blocks string
	if err := db.Writer().QueryRow(`SELECT group_concat(x) FROM (SELECT t.dir_name || ' v' || v.version || ' ' || b.key || ' ' || (b.spec_sha256 = ?) AS x
		FROM lesson_blocks b JOIN lesson_versions v ON v.id = b.lesson_version_id JOIN topics t ON t.id = v.topic_id ORDER BY x)`, pic.SHA256).Scan(&blocks); err != nil {
		t.Fatal(err)
	}
	if blocks != "01-variables v1 d1 1,02-http v1 d1 1" {
		t.Errorf("lesson_blocks = %q", blocks)
	}
	// The chapter text is linked to its topic with its own hash; the range comes from the revision (§12.6).
	var srcRel, srcSHA, topicSHA string
	var start, end, srcRows int
	db.Writer().QueryRow(`SELECT f.rel_path, f.sha256, t.source_sha256, t.source_start_line, t.source_end_line FROM topics t
		JOIN files f ON f.id = t.source_file_id WHERE t.dir_name = '02-http'`).Scan(&srcRel, &srcSHA, &topicSHA, &start, &end)
	db.Writer().QueryRow(`SELECT COUNT(*) FROM files WHERE kind = 'source'`).Scan(&srcRows)
	if srcRel != "topics/02-http/source.md" || srcSHA != fsx.HashString("### HTTP\n\n") || topicSHA != srcSHA || start != 7 || end != 8 || srcRows != 2 {
		t.Errorf("source: %s %s %s %d-%d rows %d", srcRel, srcSHA, topicSHA, start, end, srcRows)
	}
	var orphans int
	db.Writer().QueryRow(`SELECT COUNT(*) FROM files WHERE owner_id IS NULL OR presence != 'present'`).Scan(&orphans)
	if orphans != 0 {
		t.Errorf("%d files without owner or not present", orphans)
	}

	if _, err := rebuild.Run(ctx, db, root); !errors.Is(err, rebuild.ErrNotEmpty) {
		t.Errorf("second run: %v, want ErrNotEmpty", err)
	}
}

// CR-18: a copied topic folder shares its manifest's stable key; rebuild keeps both, warning about the copy.
func TestRebuildToleratesCopiedFolder(t *testing.T) {
	base := t.TempDir()
	key := keyOf(t, "HTTP")
	manifest := fmt.Sprintf(`{"schema_version":1,"topic":{"stable_key":%q,"title":"HTTP"},
		"set":{"version":1,"rubric_version":1,"created_at":"2026-11-01T10:00:00Z","generator":{"adapter":"agy","model":"m1","skill":"exercises","skill_version":"1"}},
		"exercises":[{"id":"q01","order":1,"title":"One","type":"coding","difficulty":"easy","weight":1,"answer":{"slug":"one","ext":".go","file_name":"q01-one.go"}}]}`, key)
	files := map[string]string{"roadmaps/go/rev-001.md": roadmapMD}
	for _, dir := range []string{"02-http", "02-http-bak"} {
		files["topics/"+dir+"/exercises/v1/exercises.md"] = "## [q01] One\n"
		files["topics/"+dir+"/exercises/v1/manifest.json"] = manifest
		files["topics/"+dir+"/.internal/rubric-v1.json"] = "{}"
		files["topics/"+dir+"/answers/v1/q01-one.go"] = "package main\n"
	}
	for rel, body := range files {
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	db, err := store.Open(filepath.Join(base, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root, err := fsx.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	rep, err := rebuild.Run(context.Background(), db, root)
	if err != nil {
		t.Fatal(err)
	}
	var dup int
	for _, w := range rep.Warnings {
		if strings.Contains(w, "already used") {
			dup++
			if !strings.Contains(w, "02-http-bak") {
				t.Errorf("warning names the wrong folder: %s", w)
			}
		}
	}
	if dup != 1 {
		t.Errorf("duplicate warnings = %d, want 1: %v", dup, rep.Warnings)
	}
	var topics, sets int
	db.Writer().QueryRow(`SELECT COUNT(*) FROM topics WHERE dir_name IN ('02-http', '02-http-bak')`).Scan(&topics)
	db.Writer().QueryRow(`SELECT COUNT(*) FROM exercise_sets`).Scan(&sets)
	if topics != 2 || sets != 2 {
		t.Errorf("topics %d sets %d, want 2 and 2", topics, sets)
	}
}

// CR-50: Rebuild validates report_file, skips unsupported topic folder names, and turns
// "exercise not in manifest" into a warning instead of aborting.
func TestCR50_RebuildValidatesReportFileAndWarns(t *testing.T) {
	base := t.TempDir()
	key := keyOf(t, "HTTP")

	manifest := fmt.Sprintf(`{"schema_version":1,"topic":{"stable_key":%q,"title":"HTTP"},
		"set":{"version":1,"rubric_version":1,"created_at":"2026-11-01T10:00:00Z","generator":{"adapter":"agy","model":"m1","skill":"exercises","skill_version":"1"}},
		"exercises":[{"id":"q01","order":1,"title":"One","type":"coding","difficulty":"easy","weight":1,"answer":{"slug":"one","ext":".go","file_name":"q01-one.go"}}]}`, key)

	// Attempt 1: report_file has path traversal "../x.md" (rejected by schema pattern)
	resultBadReport := fmt.Sprintf(`{"schema_version":1,"topic":{"stable_key":%q,"title":"HTTP"},"set_version":1,"attempt_no":1,"mode":"full",
		"rubric_version":1,"started_at":"2026-11-02T10:00:00Z","finished_at":"2026-11-02T10:05:00Z",
		"evaluator":{"adapter":"agy","model":"m1","skill":"evaluate","skill_version":"2"},
		"items":[{"exercise_id":"q01","weight":1,"status":"evaluated","score":80,"answer_sha256":%q,"report_file":"../x.md",
		  "criteria_scores":[{"criterion_id":"c1","awarded":8,"max":10}],"error_types":["style"]}],
		"aggregate":{"weighted_score":80,"answered_count":1,"total_count":1,"partial":false,
		 "formula":"sum(weight_i*score_i)/sum(weight_i); unanswered=0","computed_by":"app"}}`, key, fsx.HashString("ans"))

	// Attempt 2:
	// - q01 has report_file "CON.md" (passes schema regex, but rejected by fsx.ValidateSegment reserved name)
	// - q99 is not in manifest (should warn, skip q99, but record q01 and the attempt)
	resultReservedAndMissing := fmt.Sprintf(`{"schema_version":1,"topic":{"stable_key":%q,"title":"HTTP"},"set_version":1,"attempt_no":2,"mode":"full",
		"rubric_version":1,"started_at":"2026-11-02T10:10:00Z","finished_at":"2026-11-02T10:15:00Z",
		"evaluator":{"adapter":"agy","model":"m1","skill":"evaluate","skill_version":"2"},
		"items":[
		 {"exercise_id":"q01","weight":1,"status":"evaluated","score":90,"answer_sha256":%q,"report_file":"CON.md",
		  "criteria_scores":[{"criterion_id":"c1","awarded":9,"max":10}],"error_types":[]},
		 {"exercise_id":"q99","weight":1,"status":"unanswered","score":0}
		],
		"aggregate":{"weighted_score":90,"answered_count":1,"total_count":1,"partial":false,
		 "formula":"sum(weight_i*score_i)/sum(weight_i); unanswered=0","computed_by":"app"}}`, key, fsx.HashString("ans"))

	files := map[string]string{
		"roadmaps/go/rev-001.md":                          roadmapMD,
		"topics/02-http/lesson/lesson.md":                 "# HTTP\n",
		"topics/02-http/exercises/v1/exercises.md":        "## [q01] One\n",
		"topics/02-http/exercises/v1/manifest.json":       manifest,
		"topics/02-http/.internal/rubric-v1.json":         "{}",
		"topics/02-http/answers/v1/q01-one.go":            "package main\n",
		"topics/02-http/reports/v1/attempt-1/result.json": resultBadReport,
		"topics/02-http/reports/v1/attempt-1/summary.md":  "summary 1\n",
		"topics/02-http/reports/v1/attempt-2/result.json": resultReservedAndMissing,
		"topics/02-http/reports/v1/attempt-2/summary.md":  "summary 2\n",
	}

	for rel, body := range files {
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Create an unsupported topic folder ("topics/x?" on Unix; length > 220 on Windows)
	badDirName := "x?"
	if runtime.GOOS == "windows" {
		badDirName = strings.Repeat("a", 215)
	}
	badDir := filepath.Join(base, "topics", badDirName)
	if err := os.MkdirAll(badDir, 0o755); err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(filepath.Join(base, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	root, err := fsx.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	rep, err := rebuild.Run(context.Background(), db, root)
	if err != nil {
		t.Fatalf("rebuild.Run failed: %v", err)
	}

	// Check warnings
	var sawBadFolder, sawBadReport, sawReservedReport, sawMissingEx bool
	for _, w := range rep.Warnings {
		if strings.Contains(w, "topics/"+badDirName) && strings.Contains(w, "unsupported folder name") {
			sawBadFolder = true
		}
		if strings.Contains(w, "attempt-1") && strings.Contains(w, "invalid result.json") {
			sawBadReport = true
		}
		if strings.Contains(w, "attempt-2") && strings.Contains(w, "invalid report_file \"CON.md\"") {
			sawReservedReport = true
		}
		if strings.Contains(w, "exercise q99 is not in manifest v1") {
			sawMissingEx = true
		}
	}

	if !sawBadFolder {
		t.Errorf("expected warning for topics/%s, got warnings: %v", badDirName, rep.Warnings)
	}
	if !sawBadReport {
		t.Errorf("expected warning for bad report_file (attempt-1), got warnings: %v", rep.Warnings)
	}
	if !sawReservedReport {
		t.Errorf("expected warning for reserved report_file (CON.md in attempt-2), got warnings: %v", rep.Warnings)
	}
	if !sawMissingEx {
		t.Errorf("expected warning for missing exercise q99, got warnings: %v", rep.Warnings)
	}

	// Check that attempt 2 was successfully recorded and q01 was saved with NULL report_file
	var attCount int
	db.Writer().QueryRow(`SELECT COUNT(*) FROM attempts WHERE attempt_no = 2`).Scan(&attCount)
	if attCount != 1 {
		t.Errorf("attempt 2 not recorded; attCount = %d", attCount)
	}

	var q01Score int
	var reportID sql.NullInt64
	err = db.Writer().QueryRow(`SELECT i.score, i.report_file FROM attempt_items i
		JOIN exercises x ON x.id = i.exercise_id
		JOIN attempts a ON a.id = i.attempt_id
		WHERE a.attempt_no = 2 AND x.ex_id = 'q01'`).Scan(&q01Score, &reportID)
	if err != nil {
		t.Fatalf("querying attempt 2 q01: %v", err)
	}
	if q01Score != 90 {
		t.Errorf("q01 score = %d, want 90", q01Score)
	}
	if reportID.Valid {
		t.Errorf("expected report_file to be NULL for CON.md, got %d", reportID.Int64)
	}
}
