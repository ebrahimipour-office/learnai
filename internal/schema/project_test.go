package schema_test

import (
	"encoding/json"
	"strings"
	"testing"

	"learninghub/internal/schema"
)

// T19.1: the project contract rejects paths, sizes, packages and imports outside section 16.7 item 3.
func TestValidateAIProjectOutput(t *testing.T) {
	const code = "package bank\n\nimport \"errors\"\n\nfunc Deposit(n int) error { if n < 0 { return errors.New(\"neg\") }; return nil }\n"
	const test = "package bank\n\nimport \"testing\"\n\nfunc TestDeposit(t *testing.T) { if Deposit(1) != nil { t.Fatal() } }\n"
	f := func(path, content string) schema.ProjectFile { return schema.ProjectFile{Path: path, Content: content} }
	build := func(files, tests []schema.ProjectFile) []byte {
		b, _ := json.Marshal(schema.Project{Brief: "b", Files: files, Tests: tests,
			Criteria: []schema.Criterion{{ID: "c1", Description: "d", MaxPoints: 10, Category: "code_quality"}}})
		return b
	}
	ok := []schema.ProjectFile{f("bank.go", code)}
	okT := []schema.ProjectFile{f("bank_test.go", test)}
	many := []schema.ProjectFile{}
	for _, n := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		many = append(many, f(n+".go", "package bank\n"))
	}
	for _, tc := range []struct {
		name  string
		data  []byte
		valid bool
	}{
		{"valid", build(ok, okT), true},
		{"one folder", build([]schema.ProjectFile{f("store/bank.go", code)}, okT), true},
		{"eight files", build(many, okT), true},
		{"parent path", build([]schema.ProjectFile{f("../x.go", code)}, okT), false},
		{"absolute", build([]schema.ProjectFile{f("/tmp/x.go", code)}, okT), false},
		{"not go", build([]schema.ProjectFile{f("x.txt", code)}, okT), false},
		{"two folders", build([]schema.ProjectFile{f("a/b/x.go", code)}, okT), false},
		{"nine files", build(many, append(okT, f("more_test.go", strings.Replace(test, "TestDeposit", "TestMore", 1)))), false},
		{"over 64 KiB", build([]schema.ProjectFile{f("a.go", code+"//"+strings.Repeat("x", 40<<10)), f("b.go", "package bank\n//"+strings.Repeat("x", 30<<10))}, okT), false},
		{"package mismatch", build([]schema.ProjectFile{f("bank.go", code), f("other.go", "package other\n")}, okT), false},
		{"answer imports os", build([]schema.ProjectFile{f("bank.go", "package bank\n\nimport \"os\"\n\nvar _ = os.Args\n")}, okT), false},
		{"test imports os", build(ok, []schema.ProjectFile{f("bank_test.go", strings.Replace(test, `"testing"`, "(\"os\"; \"testing\")", 1))}), false},
		{"directive", build([]schema.ProjectFile{f("bank.go", "//go:build linux\n\n"+code)}, okT), false},
		{"duplicate", build([]schema.ProjectFile{f("bank.go", code), f("bank.go", code)}, okT), false},
		{"test in files", build([]schema.ProjectFile{f("x_test.go", test)}, okT), false},
		{"tests not _test.go", build(ok, []schema.ProjectFile{f("bank2.go", test)}), false},
		{"no TestXxx", build(ok, []schema.ProjectFile{f("bank_test.go", "package bank\n")}), false},
		{"does not parse", build([]schema.ProjectFile{f("bank.go", "package bank\nfunc {")}, okT), false},
		{"upper case", build([]schema.ProjectFile{f("Bank.go", code)}, okT), false},
	} {
		if _, err := schema.ValidateAIProjectOutput(tc.data); (err == nil) != tc.valid {
			t.Errorf("%s: err = %v, want valid=%v", tc.name, err, tc.valid)
		}
	}
}

// T19.3: the AI grade must score every project criterion once, within its max.
func TestValidateAIProjectEvaluation(t *testing.T) {
	crit := []schema.Criterion{{ID: "c1", MaxPoints: 60}, {ID: "c2", MaxPoints: 40}}
	grade := func(scores string) []byte {
		return []byte(`{"criteria_scores":[` + scores + `],"errors":[],"strengths":["s"],"teaching_notes_markdown":"n"}`)
	}
	ok := `{"criterion_id":"c1","awarded":60,"comment":""},{"criterion_id":"c2","awarded":10,"comment":""}`
	if e, err := schema.ValidateAIProjectEvaluation(grade(ok), crit); err != nil || len(e.CriteriaScores) != 2 {
		t.Fatalf("valid grade: %v %+v", err, e)
	}
	for name, scores := range map[string]string{
		"over max": `{"criterion_id":"c1","awarded":61,"comment":""},{"criterion_id":"c2","awarded":0,"comment":""}`,
		"missing":  `{"criterion_id":"c1","awarded":1,"comment":""}`,
		"twice":    `{"criterion_id":"c1","awarded":1,"comment":""},{"criterion_id":"c1","awarded":1,"comment":""},{"criterion_id":"c2","awarded":0,"comment":""}`,
		"unknown":  `{"criterion_id":"c9","awarded":1,"comment":""},{"criterion_id":"c1","awarded":1,"comment":""},{"criterion_id":"c2","awarded":0,"comment":""}`,
	} {
		if _, err := schema.ValidateAIProjectEvaluation(grade(scores), crit); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}
