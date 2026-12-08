package ai

import "testing"

// TestMessage: adapter error texts come from the i18n catalog in the UI language (T19.5c).
func TestMessage(t *testing.T) {
	if got := Message("en", "timeout"); got != "The run exceeded its time limit." {
		t.Errorf("en = %q", got)
	}
	if got := Message("fa", "timeout"); got != "زمان اجرا از سقف مجاز گذشت." {
		t.Errorf("fa = %q", got)
	}
	if got := Message("en", "internal"); got != "" {
		t.Errorf("a non-adapter code has no message, got %q", got)
	}
}
