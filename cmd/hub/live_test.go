package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"learninghub/internal/ai/fake"
	"learninghub/internal/fsx"
)

func TestDoctorLive(t *testing.T) {
	dir := t.TempDir()
	root, err := fsx.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, c := range []struct {
		ad   *fake.Adapter
		ok   bool
		want string
	}{
		{&fake.Adapter{Scenario: fake.OK, Output: json.RawMessage(`{"answer":"pong"}`)}, true, "[OK] live fake"},
		{&fake.Adapter{Scenario: fake.OK, Output: json.RawMessage(`{"answer":"ping"}`)}, false, "[FAIL] live fake: invalid_output"},
		{&fake.Adapter{Scenario: fake.RateLimited}, false, "[FAIL] live fake: rate_limited"},
	} {
		var out strings.Builder
		if got := doctorLive(context.Background(), c.ad, root, &out); got != c.ok || !strings.Contains(out.String(), c.want) {
			t.Errorf("ok=%t out=%q, want ok=%t and %q", got, out.String(), c.ok, c.want)
		}
		if p := c.ad.Calls(); len(p) != 1 || !strings.Contains(p[0], "pong") {
			t.Errorf("prompts: %q", p)
		}
	}
	// The scratch sandbox is removed after every run.
	if left, _ := os.ReadDir(filepath.Join(dir, ".app", "work")); len(left) != 0 {
		t.Errorf("sandbox left behind: %v", left)
	}
}
