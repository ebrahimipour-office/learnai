//go:build !windows

package fsx

// RetryBusy runs rename once: only Windows refuses to move a file that another program has open.
func RetryBusy(rename func() error) error { return rename() }
