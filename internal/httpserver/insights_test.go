package httpserver_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestInsights(t *testing.T) {
	e := newEnv(t)
	get := func() string {
		t.Helper()
		rec := e.do(httptest.NewRequest(http.MethodGet, "/insights", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("/insights: %d", rec.Code)
		}
		return rec.Body.String()
	}
	if b := get(); !strings.Contains(b, "هنوز تمرینی ارزیابی نشده") {
		t.Fatalf("no data: want the empty note\n%s", b)
	}

	e.exerciseSet()
	e.evaluate("q01", "q02")
	// q01 is evaluated in attempt 1; attempt 2 carries it over and re-evaluates q02. Only evaluated items
	// have criteria rows, so q01 counts once and q02 uses its newest evaluation.
	e.evaluate("q02")
	if _, err := e.db.Writer().Exec(`
		INSERT INTO attempt_criteria SELECT i.id, 'c1', 'concept', 2, 10 FROM attempt_items i JOIN exercises x ON x.id = i.exercise_id WHERE x.ex_id = 'q01';
		INSERT INTO attempt_criteria SELECT i.id, 'c1', 'correctness', 9, 10 FROM attempt_items i JOIN exercises x ON x.id = i.exercise_id WHERE x.ex_id = 'q02' AND i.attempt_id = 1;
		INSERT INTO attempt_criteria SELECT i.id, 'c1', 'correctness', 3, 10 FROM attempt_items i JOIN exercises x ON x.id = i.exercise_id WHERE x.ex_id = 'q02' AND i.attempt_id = 2;
		UPDATE attempt_items SET error_types = '["conceptual","conceptual"]'`); err != nil {
		t.Fatal(err)
	}
	b := get()
	// concept 2/10 (20%) is weaker than correctness 3/10 (the stale 9/10 of attempt 1 is ignored).
	i, j := strings.Index(b, "مفهوم"), strings.Index(b, "درستی")
	if i < 0 || j < 0 || i > j || !strings.Contains(b, "۲ از ۱۰") || !strings.Contains(b, "۳ از ۱۰") || strings.Contains(b, "۹ از ۱۰") {
		t.Errorf("categories: want concept before correctness, newest evaluation only\n%s", b)
	}
	if !strings.Contains(b, `<a href="/insights" aria-current="page">`) {
		t.Error("nav link missing")
	}
}
