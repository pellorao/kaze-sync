package vmctl

import (
	"os/exec"
	"testing"
	"time"
)

// A receiver that exits early must not leave the sender blocked on a full pipe.
func TestPipeTarReceiverExitsEarly(t *testing.T) {
	done := make(chan error, 1)
	go func() {
		done <- pipeTar(exec.Command("head", "-c", "10000000", "/dev/zero"), exec.Command("sh", "-c", "exit 1"))
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a failed receiver was not reported")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("pipeTar hangs when the receiver exits early")
	}
}

func TestPipeTarOK(t *testing.T) {
	if err := pipeTar(exec.Command("head", "-c", "1000000", "/dev/zero"), exec.Command("sh", "-c", "cat >/dev/null")); err != nil {
		t.Fatal(err)
	}
}

// A receiver that has read what it needs and exits at once (tar at its end marker) succeeds, whatever the sender's
// exit status: the sender may still be finishing when the receiver is done.
func TestPipeTarReceiverFirst(t *testing.T) {
	if err := pipeTar(exec.Command("sh", "-c", "printf a; sleep 0.2"), exec.Command("head", "-c", "1")); err != nil {
		t.Fatal(err)
	}
}
