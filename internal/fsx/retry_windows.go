package fsx

import (
	"errors"
	"time"

	"golang.org/x/sys/windows"
)

// RetryBusy runs a rename again, for up to 2 seconds, while Windows reports that another program holds
// the file: virus scanners and indexers open fresh files for a moment (CR-133). A rename that is refused
// for good returns the same error, 2 seconds later.
func RetryBusy(rename func() error) error {
	deadline := time.Now().Add(2 * time.Second)
	for wait := 5 * time.Millisecond; ; wait = min(2*wait, 200*time.Millisecond) {
		err := rename()
		busy := errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
		if !busy || time.Now().Add(wait).After(deadline) {
			return err
		}
		time.Sleep(wait)
	}
}
