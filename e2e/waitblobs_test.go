package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// A limit of -1 gives up on the first pass: the wait counts whole seconds (date +%s), so with 0 it would spin up to one
// second for the boundary, and the test needs a real give-up, not the elapsed time.
func TestWaitBlobsCmd(t *testing.T) {
	dir := t.TempDir()
	blobs := filepath.Join(dir, "var", "blobs")
	os.MkdirAll(blobs, 0o755)
	os.WriteFile(filepath.Join(blobs, "a"), nil, 0o644)
	if out, err := exec.Command("sh", "-c", waitBlobsCmd(dir, 1, 5)).CombinedOutput(); err != nil {
		t.Fatalf("enough files: %v %s", err, out)
	}
	start := time.Now()
	if err := exec.Command("sh", "-c", waitBlobsCmd(dir, 2, -1)).Run(); err == nil {
		t.Fatal("the wait never gives up")
	}
	if time.Since(start) > 10*time.Second {
		t.Fatalf("gave up after %v", time.Since(start))
	}
}

// The wait succeeds when the files appear while it is looping (the last failed test of the loop must not leak out).
func TestWaitBlobsCmdAppears(t *testing.T) {
	dir := t.TempDir()
	blobs := filepath.Join(dir, "var", "blobs")
	os.MkdirAll(blobs, 0o755)
	time.AfterFunc(60*time.Millisecond, func() { os.WriteFile(filepath.Join(blobs, "a"), nil, 0o644) })
	if out, err := exec.Command("sh", "-c", waitBlobsCmd(dir, 1, 20)).CombinedOutput(); err != nil {
		t.Fatalf("files appear later: %v %s", err, out)
	}
}
