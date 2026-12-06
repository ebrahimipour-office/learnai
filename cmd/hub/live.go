package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"learninghub/internal/ai"
	"learninghub/internal/fsx"
)

// pongSchema is the tiny output contract of `doctor --live` and of the decoder fixtures (TDD §15.5).
var pongSchema = []byte(`{"type":"object","properties":{"answer":{"type":"string"}},"required":["answer"],"additionalProperties":false}`)

const pongPrompt = `This is a connectivity check. Do not read any file or use any tool. Return the output object with its "answer" field set to the word pong.`

// doctorLive sends one real {"answer":"pong"} request through ad (it spends tokens, so only with --live)
// and prints OK with time and tokens, or the classified error, plus the raw log dir for fixtures.
func doctorLive(ctx context.Context, ad ai.Adapter, root *fsx.Root, w io.Writer) bool {
	work := ".app/work/doctor-" + rand.Text()
	defer root.RemoveAll(work)
	// The API adapter sends these three as its system prompt; the CLIs ignore them.
	for _, f := range []string{"SKILL.md", "AGENTS.md", "profile.md"} {
		if err := root.WriteNew(work+"/"+f, []byte("# connectivity check\n"), 0o644); err != nil {
			fmt.Fprintf(w, "[FAIL] live: sandbox: %v\n", err)
			return false
		}
	}
	resp, err := ad.Run(ctx, ai.Request{
		Task: "doctor", Skill: ai.SkillRef{Name: "doctor", Version: "1"}, Prompt: pongPrompt,
		WorkDir: filepath.Join(root.BaseDir(), filepath.FromSlash(work)), OutputSchema: pongSchema,
		Timeout: 3 * time.Minute, StallTimeout: time.Minute,
	}, nil)
	if err == nil {
		var v struct{ Answer string }
		if json.Unmarshal(resp.Structured, &v) != nil || v.Answer != "pong" {
			err = fmt.Errorf("%w: got %s", ai.ErrInvalidOutput, bytes.TrimSpace(resp.Structured))
		}
	}
	if err != nil {
		fmt.Fprintf(w, "[FAIL] live %s: %s: %v\n", ad.Name(), ai.Code(err), err)
	} else {
		fmt.Fprintf(w, "[OK] live %s: %s, tokens in=%d out=%d total=%d\n", ad.Name(),
			resp.Duration.Round(time.Millisecond), resp.Usage.InputTokens, resp.Usage.OutputTokens, resp.Usage.TotalTokens)
	}
	if resp != nil && resp.RawLogDir != "" {
		fmt.Fprintf(w, "  raw log: %s\n", resp.RawLogDir)
	}
	return err == nil
}
