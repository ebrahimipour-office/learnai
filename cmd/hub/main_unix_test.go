//go:build unix

package main

import (
	"bufio"
	"bytes"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// CR-23: SIGHUP (terminal closed) must trigger the graceful path, so serve exits 0
// instead of being killed by the default SIGHUP action.
func TestServeShutsDownGracefullyOnSIGHUP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(cfg, []byte("base_dir = '"+dir+"'\nlisten = '"+addr+"'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestServeExitsNonZeroWhenPortTaken$")
	cmd.Env = append(os.Environ(), "HUB_TEST_SERVE=1", "HUB_TEST_CONFIG="+cfg)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if c, err := net.Dial("tcp", addr); err == nil {
			c.Close()
			break
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			t.Fatal("serve did not start listening")
		}
	}
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("want graceful exit 0 after SIGHUP, got %v", err)
		}
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("serve did not exit after SIGHUP")
	}
}

// F-29: stdout carries the address once, only after the port is bound, and --open with no
// browser opener available leaves the server running.
func TestServePrintsURLAndSurvivesOpenFailure(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(cfg, []byte("base_dir = '"+dir+"'\nlisten = '"+addr+"'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd := exec.Command(os.Args[0], "-test.run=^TestServeExitsNonZeroWhenPortTaken$")
	// An empty PATH and no DISPLAY: xdg-open cannot run.
	cmd.Env = append(os.Environ(), "HUB_TEST_SERVE=1", "HUB_TEST_CONFIG="+cfg, "HUB_TEST_ARGS=--open", "PATH="+dir, "DISPLAY=", "WAYLAND_DISPLAY=")
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	want := "http://" + addr
	lines := make(chan string)
	go func() {
		for sc := bufio.NewScanner(out); sc.Scan(); {
			lines <- sc.Text()
		}
		close(lines)
	}()
	var stdout []string
	select {
	case l, ok := <-lines:
		if !ok || !strings.Contains(l, want) {
			_ = cmd.Process.Kill()
			t.Fatalf("first stdout line must hold %s, got %q", want, l)
		}
		stdout = append(stdout, l)
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("no URL on stdout")
	}
	c, err := net.Dial("tcp", addr) // the line is printed only once the port is ours
	if err != nil {
		t.Fatalf("URL printed but port not bound: %v", err)
	}
	c.Close()
	time.Sleep(300 * time.Millisecond) // give the failed opener time to report
	if c, err := net.Dial("tcp", addr); err != nil {
		t.Fatalf("serve stopped after --open failed: %v", err)
	} else {
		c.Close()
	}
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	for l := range lines { // drained before Wait, which closes the pipe
		stdout = append(stdout, l)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("want exit 0 after --open failed, got %v\n%s", err, stderr.String())
	}
	if all := strings.Join(stdout, "\n"); strings.Count(all, want) != 1 || strings.Contains(all, "{") {
		t.Fatalf("stdout must hold the URL once and no JSON logs:\n%s", all)
	}
	if !strings.Contains(stderr.String(), "Could not open a browser") {
		t.Fatalf("want a note about the browser on stderr:\n%s", stderr.String())
	}
}
