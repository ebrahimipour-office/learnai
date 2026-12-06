package main

import (
	"context"
	"fmt"
	"io"
	"time"

	"learninghub/internal/ai"
	"learninghub/internal/fsx"
)

// doctorLive runs ai.LiveCheck (it spends tokens, so only with --live) and prints OK with time
// and tokens, or the classified error, plus the raw log dir for fixtures.
func doctorLive(ctx context.Context, ad ai.Adapter, root *fsx.Root, w io.Writer) bool {
	res, err := ai.LiveCheck(ctx, ad, root)
	if err != nil {
		fmt.Fprintf(w, "[FAIL] live %s: %s: %v\n", ad.Name(), ai.Code(err), err)
	} else {
		fmt.Fprintf(w, "[OK] live %s: %s, tokens in=%d out=%d total=%d\n", ad.Name(),
			res.Duration.Round(time.Millisecond), res.Usage.InputTokens, res.Usage.OutputTokens, res.Usage.TotalTokens)
	}
	if res.RawLogDir != "" {
		fmt.Fprintf(w, "  raw log: %s\n", res.RawLogDir)
	}
	return err == nil
}
