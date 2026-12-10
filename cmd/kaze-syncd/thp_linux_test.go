package main

import (
	"os"
	"strings"
	"testing"
)

func TestHugePagesAreDisabled(t *testing.T) {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(string(b), "\n") {
		if strings.HasPrefix(line, "THP_enabled:") {
			if got := strings.TrimSpace(strings.TrimPrefix(line, "THP_enabled:")); got != "0" {
				t.Fatalf("THP_enabled is %q, want 0", got)
			}
			return
		}
	}
	t.Skip("the kernel does not report THP_enabled")
}
