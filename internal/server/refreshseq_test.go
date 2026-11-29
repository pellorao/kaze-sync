package server

import (
	"os/exec"
	"testing"
)

// refresh() in web/app.js numbers its requests: an older response must not overwrite a newer one.
func TestRefreshSeqScript(t *testing.T) {
	t.Parallel()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	cmd := exec.Command(node, "--test", "refreshseq.test.js")
	cmd.Dir = "jstest"
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
