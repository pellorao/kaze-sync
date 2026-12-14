package server

import (
	"os/exec"
	"testing"
)

// runJSTest runs one file of jstest/ with node's built-in test runner; the test is skipped where node is not installed.
func runJSTest(t *testing.T, file string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	cmd := exec.Command(node, "--test", file)
	cmd.Dir = "jstest"
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
