package httpserver

import (
	"strings"

	"learninghub/internal/jobs"
	"learninghub/internal/services/drills"
	"learninghub/internal/services/projects"
)

// jobTexts are the fixed Persian texts stored in jobs.error_message (CR-92). They stay Persian in the
// database, so jobs from before a UI language change still read right; jobText translates them on display.
var jobTexts = []struct{ fa, key string }{
	{jobs.InterruptedMessage, "job.text.interrupted"},
	{jobs.LateCancelMessage, "job.text.late_cancel"},
	{drills.RunTestsOffText, "job.text.run_tests_off"},
	{drills.NoneRunnableText, "job.text.none_runnable"},
	{projects.NoProjectText, "job.text.no_project"},
}

// jobText replaces each known fixed text in a stored job message with its UI-language version.
func (a *app) jobText(msg string) string {
	for _, t := range jobTexts {
		msg = strings.ReplaceAll(msg, t.fa, a.t(t.key))
	}
	return msg
}
