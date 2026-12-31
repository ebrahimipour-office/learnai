package httpserver_test

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

// nodeCommand runs script with args as process.argv[1], [2], … They go over stdin: app.js is one of them, and Windows
// allows a command line of only 32767 characters.
func nodeCommand(t *testing.T, node, script string, args ...string) *exec.Cmd {
	t.Helper()
	in, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, "-e", `process.argv.push(...JSON.parse(require("fs").readFileSync(0, "utf8")));`+script)
	cmd.Stdin = strings.NewReader(string(in))
	return cmd
}
