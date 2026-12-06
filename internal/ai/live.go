package ai

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"path/filepath"
	"time"

	"learninghub/internal/fsx"
)

// pongSchema is the tiny output contract of the live check and of the decoder fixtures (TDD §15.5).
var pongSchema = []byte(`{"type":"object","properties":{"answer":{"type":"string"}},"required":["answer"],"additionalProperties":false}`)

const pongPrompt = `This is a connectivity check. Do not read any file or use any tool. Return the output object with its "answer" field set to the word pong.`

// LiveResult is what one live check measured; RawLogDir is set even on failure when the tool logged.
type LiveResult struct {
	Adapter   string
	Duration  time.Duration
	Usage     Usage
	RawLogDir string
}

// LiveCheck sends one real {"answer":"pong"} request through ad (it spends tokens) from a
// scratch sandbox under .app/work that is removed afterwards (`hub doctor --live`, /settings).
func LiveCheck(ctx context.Context, ad Adapter, root *fsx.Root) (LiveResult, error) {
	res := LiveResult{Adapter: ad.Name()}
	work := ".app/work/doctor-" + rand.Text()
	defer root.RemoveAll(work)
	// The API adapter sends these three as its system prompt; the CLIs ignore them.
	for _, f := range []string{"SKILL.md", "AGENTS.md", "profile.md"} {
		if err := root.WriteNew(work+"/"+f, []byte("# connectivity check\n"), 0o644); err != nil {
			return res, fmt.Errorf("sandbox: %w", err)
		}
	}
	resp, err := ad.Run(ctx, Request{
		Task: "doctor", Skill: SkillRef{Name: "doctor", Version: "1"}, Prompt: pongPrompt,
		WorkDir: filepath.Join(root.BaseDir(), filepath.FromSlash(work)), OutputSchema: pongSchema,
		Timeout: 3 * time.Minute, StallTimeout: time.Minute,
	}, nil)
	if resp != nil {
		res.Duration, res.Usage, res.RawLogDir = resp.Duration, resp.Usage, resp.RawLogDir
	}
	if err == nil {
		var v struct{ Answer string }
		if json.Unmarshal(resp.Structured, &v) != nil || v.Answer != "pong" {
			err = fmt.Errorf("%w: got %s", ErrInvalidOutput, bytes.TrimSpace(resp.Structured))
		}
	}
	return res, err
}
