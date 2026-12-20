//go:build windows

package main

// shortcut: no disk check on Windows (server mode targets Linux); add GetDiskFreeSpaceEx if that changes.
func freeBytes(string) (uint64, error) { return 1 << 62, nil }
