package client

import (
	"testing"
	"time"
)

// A file named .syncsaved makes the save-away path fail: it returns the error and does not wait for a name that
// never turns free.
func TestSaveAwayReturnsTheErrorWhenSyncsavedIsAFile(t *testing.T) {
	t.Parallel()
	_, _, _, g := setup(t)
	g.put(".syncsaved", []byte("not a directory"))
	g.put("a.txt", []byte("x"))
	done := make(chan error, 1)
	go func() { done <- g.f.saveAway("a.txt") }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("saveAway into a file named .syncsaved succeeded")
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("saveAway does not return")
	}
}
