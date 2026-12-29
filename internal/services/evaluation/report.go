package evaluation

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"learninghub/internal/fsx"
	"learninghub/internal/render"
	"learninghub/internal/schema"
	"learninghub/internal/scoring"
)

// Evaluation is a validated ai-evaluation-output (see Check).
type Evaluation struct {
	ExerciseID     string `json:"exercise_id"`
	CriteriaScores []struct {
		CriterionID string `json:"criterion_id"`
		Awarded     int    `json:"awarded"`
		Comment     string `json:"comment"`
		Evidence    string `json:"evidence"`
	} `json:"criteria_scores"`
	Score  int `json:"score"`
	Errors []struct {
		Category    string `json:"category"`
		Severity    string `json:"severity"`
		Description string `json:"description"`
		Location    string `json:"location"`
	} `json:"errors"`
	Strengths       []string `json:"strengths"`
	CorrectedAnswer struct {
		Format   string `json:"format"`
		Language string `json:"language"`
		Content  string `json:"content"`
	} `json:"corrected_answer"`
	TeachingNotesMarkdown string `json:"teaching_notes_markdown"`
}

// ReportInput is everything one qNN-report.md is built from (R3.5).
type ReportInput struct {
	Weight          float64
	Question        []byte // the exercise's exercises.md section, "## [qNN] title" included
	Answer          []byte // the answer file's exact bytes
	TemplateNormSHA string // topics.Exercise.TemplateNormSHA; "" = skip the template check
	Rubric          schema.RubricExercise
	Eval            Evaluation
	AttemptNo       int
	RubricVersion   int
	SkillVersion    string
	Date            string          // RFC 3339
	Compile         *schema.Compile // T11.4 go build result (vet text as a note); nil = not checked
	Tests           *schema.Compile // T12.4 go test result; nil = not run
}

func ReportFile(exID string) string { return exID + "-report.md" }

const rawMarker = "<!-- raw-answer sha256="

var errorCategories = []struct{ key, label string }{
	{"conceptual", "مفهومی"}, {"logical", "منطقی"}, {"technical", "فنی"}, {"style", "سبک"}, {"omission", "جاافتادگی"},
}

var severityLabel = map[string]string{"minor": "جزئی", "major": "مهم", "critical": "بحرانی"} // the schema's enum

// reportDate is an RFC 3339 time as a code span, which the page keeps left-to-right (CR-154).
func reportDate(s string) string {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		s = t.UTC().Format("2006-01-02 15:04 UTC")
	}
	return "`" + s + "`"
}

// Report builds qNN-report.md, its result.json item and its review flags (Flags). The official score is the sum of awarded
// points (scoring), never the AI's own score; the answer is embedded byte-for-byte (R11.2-5).
func Report(in ReportInput) ([]byte, schema.ResultItem, []string) {
	id := in.Rubric.ID
	maxPts := map[string]int{}
	for _, c := range in.Rubric.Criteria {
		maxPts[c.ID] = c.MaxPoints
	}
	awarded := map[string]int{}
	comments := map[string]string{}
	evidence := map[string]string{}
	unmatched := false
	var cs []schema.CriteriaScore
	for _, c := range in.Eval.CriteriaScores {
		awarded[c.CriterionID], comments[c.CriterionID] = c.Awarded, c.Comment
		if c.Evidence != "" {
			evidence[c.CriterionID] = c.Evidence
			unmatched = unmatched || c.Awarded > 0 && !QuoteInAnswer(in.Answer, c.Evidence, "")
		}
	}
	for _, c := range in.Rubric.Criteria { // rubric order, so reports and result.json are stable
		cs = append(cs, schema.CriteriaScore{CriterionID: c.ID, Awarded: awarded[c.ID], Max: c.MaxPoints})
	}
	score, mismatch := scoring.ExerciseScore(cs, in.Eval.Score)
	sha := fsx.HashBytes(in.Answer)
	flags := Flags(in.Answer, in.TemplateNormSHA, score)
	if unmatched {
		flags = append(flags, FlagEvidenceUnmatched)
	}
	if in.Compile != nil && in.Compile.Status == compileFailed {
		flags = append(flags, FlagCompileFailed)
	}
	if in.Tests != nil && in.Tests.Status == compileFailed {
		flags = append(flags, FlagTestsFailed)
	}

	var b bytes.Buffer
	fmt.Fprintf(&b, "# گزارش تصحیح %s\n\n", id)
	fmt.Fprintf(&b, "- تلاش: %d\n- تاریخ: %s\n- نسخه Rubric: %d\n- نسخه Skill: %s\n\n", in.AttemptNo, reportDate(in.Date), in.RubricVersion, in.SkillVersion)
	if len(flags) > 0 {
		b.WriteString("> **نیازمند بازبینی**\n")
		for _, f := range flags {
			fmt.Fprintf(&b, "> - %s\n", flagText[f])
		}
		b.WriteString("\n")
	}
	b.Write(bytes.TrimRight(in.Question, "\n"))
	b.WriteString("\n\n## پاسخ شما (متن خام)\n\n")
	fmt.Fprintf(&b, "%s%s -->\n", rawMarker, sha)
	f := fence(in.Answer)
	b.WriteString(f + "\n")
	b.Write(in.Answer)
	b.WriteString("\n" + f + "\n")

	fmt.Fprintf(&b, "\n## نمره: %d از 100\n\n", score)
	if mismatch {
		fmt.Fprintf(&b, "> نمره اعلام‌شده توسط AI %d بود؛ نمره رسمی جمع امتیاز معیارهاست.\n\n", in.Eval.Score)
	}
	b.WriteString("| معیار | شرح | امتیاز | حداکثر | نظر |\n|---|---|---|---|---|\n")
	for _, c := range in.Rubric.Criteria {
		fmt.Fprintf(&b, "| %s | %s | %d | %d | %s |\n", cell(c.ID), cell(c.Description), awarded[c.ID], c.MaxPoints, cell(comments[c.ID]))
	}
	var quotes []string
	for _, c := range in.Rubric.Criteria {
		if e := evidence[c.ID]; e != "" {
			quotes = append(quotes, fmt.Sprintf("- %s: «%s»", c.ID, cell(e)))
		}
	}
	if len(quotes) > 0 {
		b.WriteString("\n**نقل‌قول از پاسخ برای هر معیار:**\n\n" + strings.Join(quotes, "\n") + "\n")
	}

	for _, c := range []struct {
		title string
		r     *schema.Compile
	}{{"بررسی کامپایل (go build)", in.Compile}, {"آزمون‌ها (go test)", in.Tests}} {
		if c.r == nil {
			continue
		}
		label := map[string]string{compileOK: "موفق", compileFailed: "ناموفق", compileSkipped: "انجام نشد"}[c.r.Status]
		fmt.Fprintf(&b, "\n## %s: %s\n\n", c.title, label)
		if c.r.Output != "" {
			f := fence([]byte(c.r.Output))
			fmt.Fprintf(&b, "%stext\n%s\n%s\n", f, c.r.Output, f)
		}
	}

	b.WriteString("\n## خطاها\n\n")
	var types []string
	for _, cat := range errorCategories {
		first := true
		for _, e := range in.Eval.Errors {
			if e.Category != cat.key {
				continue
			}
			if first {
				fmt.Fprintf(&b, "### %s\n\n", cat.label)
				types, first = append(types, cat.key), false
			}
			fmt.Fprintf(&b, "- **[%s]** %s", severityLabel[e.Severity], oneLine(e.Description))
			if loc := oneLine(e.Location); loc != "" {
				fmt.Fprintf(&b, " — `%s`", strings.ReplaceAll(loc, "`", "'"))
			}
			b.WriteString("\n")
		}
		if !first {
			b.WriteString("\n")
		}
	}
	if len(types) == 0 {
		b.WriteString("خطایی ثبت نشد.\n\n")
	}

	if len(in.Eval.Strengths) > 0 {
		b.WriteString("## نقاط قوت\n\n")
		for _, s := range in.Eval.Strengths {
			fmt.Fprintf(&b, "- %s\n", oneLine(s))
		}
		b.WriteString("\n")
	}

	b.WriteString("## پاسخ اصلاح‌شده\n\n")
	ca := render.StripBidi(in.Eval.CorrectedAnswer.Content)
	if in.Eval.CorrectedAnswer.Format == "code" {
		f := fence([]byte(ca))
		fmt.Fprintf(&b, "%s%s\n%s\n%s\n", f, oneLine(in.Eval.CorrectedAnswer.Language), ca, f)
	} else {
		b.WriteString(strings.TrimSpace(ca) + "\n")
	}
	b.WriteString("\n## توضیح آموزشی\n\n")
	b.WriteString(strings.TrimSpace(render.StripBidi(in.Eval.TeachingNotesMarkdown)) + "\n")

	rf := ReportFile(id)
	return b.Bytes(), schema.ResultItem{ExerciseID: id, Weight: in.Weight, Status: "evaluated", Score: score,
		AnswerSHA256: &sha, ReportFile: &rf, CriteriaScores: cs, ErrorTypes: types, Compile: in.Compile, Tests: in.Tests}, flags
}

// RawAnswer returns the answer bytes embedded in a report built by Report.
func RawAnswer(report []byte) ([]byte, bool) {
	answer, _, ok := SplitReport(report)
	return answer, ok
}

// SplitReport returns the answer embedded in a report built by Report, and what follows it: the score,
// the criteria and the feedback.
func SplitReport(report []byte) (answer, feedback []byte, ok bool) {
	i := bytes.Index(report, []byte(rawMarker))
	if i < 0 {
		return nil, nil, false
	}
	rest := report[i:]
	nl := bytes.IndexByte(rest, '\n')
	if nl < 0 {
		return nil, nil, false
	}
	rest = rest[nl+1:]
	nl = bytes.IndexByte(rest, '\n')
	if nl < 0 {
		return nil, nil, false
	}
	f := rest[:nl]
	body := rest[nl+1:]
	// fence() is longer than any backtick run in the answer, so the first closing fence is ours.
	closing := append(append([]byte("\n"), f...), '\n')
	end := bytes.Index(body, closing)
	if end < 0 {
		return nil, nil, false
	}
	return body[:end], body[end+len(closing):], true
}

// Summary builds summary.md: topic score, the «ناقص» label and the exercise table.
// flagged marks the exercises needing review.
func Summary(res *schema.Result, titles map[string]string, flagged map[string]bool) []byte {
	a := res.Aggregate
	var b bytes.Buffer
	fmt.Fprintf(&b, "# خلاصه ارزیابی — %s\n\n", oneLine(res.Topic.Title))
	fmt.Fprintf(&b, "- تلاش: %d (%s)\n- مجموعه: v%d · نسخه Rubric: %d\n- تاریخ: %s\n\n",
		res.AttemptNo, res.Mode, res.SetVersion, res.RubricVersion, reportDate(res.FinishedAt))
	fmt.Fprintf(&b, "## نمره موضوع: %s از 100\n\n", trimFloat(a.WeightedScore))
	if a.Partial {
		fmt.Fprintf(&b, "**ناقص (%d از %d پاسخ‌داده‌شده)**\n\n", a.AnsweredCount, a.TotalCount)
	}
	b.WriteString("| تمرین | عنوان | وزن | وضعیت | نمره |\n|---|---|---|---|---|\n")
	status := map[string]string{"evaluated": "ارزیابی‌شده", "carried_over": "منتقل‌شده", "unanswered": "بدون پاسخ"}
	for _, it := range res.Items {
		id := it.ExerciseID
		if it.ReportFile != nil {
			id = fmt.Sprintf("[%s](%s)", id, *it.ReportFile)
		}
		st := status[it.Status]
		if it.CarriedFromAttempt != nil {
			st = fmt.Sprintf("%s از تلاش %d", st, *it.CarriedFromAttempt)
		}
		switch {
		case it.Excluded:
			st = "مستثنا توسط شما (تمرین خراب)"
		case flagged[it.ExerciseID] && it.Status == "unanswered": // only needs_review flags an unanswered item
			st = "نیازمند بازبینی دستی (ارسال نشد؛ نمره ۰)"
		case flagged[it.ExerciseID]:
			st += "، نیازمند بازبینی"
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %d |\n", id, cell(titles[it.ExerciseID]), trimFloat(it.Weight), st, it.Score)
	}
	fmt.Fprintf(&b, "\nفرمول: `%s` — محاسبه توسط نرم‌افزار.\n", a.Formula)
	return b.Bytes()
}

// ResultJSON sets the aggregate from scoring (never the AI) and returns result.json, validated
// against the schema and cross-checked against the manifest (section 5.3).
func ResultJSON(res *schema.Result, m *schema.Manifest) ([]byte, error) {
	res.SchemaVersion = 1
	res.Aggregate = scoring.Aggregate(res.Items)
	b, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return nil, err
	}
	b = append(b, '\n')
	if err := schema.ValidateResult(b); err != nil {
		return nil, err
	}
	if err := schema.CrossCheckResult(res, m); err != nil {
		return nil, err
	}
	return b, nil
}

// fence returns a backtick fence longer than any backtick run in b, so b cannot close it.
func fence(b []byte) string {
	n, run := 3, 0
	for _, c := range b {
		if c != '`' {
			run = 0
			continue
		}
		if run++; run >= n {
			n = run + 1
		}
	}
	return strings.Repeat("`", n)
}

func oneLine(s string) string { return strings.Join(strings.Fields(render.StripBidi(s)), " ") }

func cell(s string) string { return strings.ReplaceAll(oneLine(s), "|", `\|`) }

func trimFloat(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }
