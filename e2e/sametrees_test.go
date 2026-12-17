package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSameSizes(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	w := func(root, p, data string) {
		os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755)
		if err := os.WriteFile(filepath.Join(root, p), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	w(a, "x/f", "abc")
	w(a, ".syncroot", "")
	if ok, _ := sameSizes(a, b, 1); ok {
		t.Fatal("an empty side counts as the same")
	}
	w(b, "x/f", "abcd")
	if ok, _ := sameSizes(a, b, 1); ok {
		t.Fatal("different sizes count as the same")
	}
	w(b, "x/f", "xyz") // same size, other content: the size check passes, the hash check decides
	if ok, err := sameSizes(a, b, 1); !ok {
		t.Fatalf("same sizes: %v", err)
	}
	if ok, _ := sameSizes(a, b, 2); ok {
		t.Fatal("min not honoured")
	}
}

func TestSideDiff(t *testing.T) {
	a := map[string]int64{"x": 1, "only-l": 2}
	b := map[string]int64{"x": 1, "only-w1": 3, "only-w2": 4}
	want := "; only on Linux: [only-l]; only on Windows: [only-w1, only-w2]"
	if got := sideDiff(a, b); got != want {
		t.Fatalf("got %q", got)
	}
}

func TestWalkSyncedSkipsMarkers(t *testing.T) {
	root := t.TempDir()
	for _, p := range []string{"a", "d/b", ".syncroot", "d/.syncpart-x"} {
		os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755)
		os.WriteFile(filepath.Join(root, p), []byte("x"), 0o644)
	}
	var got []string
	err := walkSynced(root, func(p, rel string, e fs.DirEntry) error {
		got = append(got, rel)
		return nil
	})
	if err != nil || strings.Join(got, ",") != "a,d/b" {
		t.Fatalf("got %v, %v", got, err)
	}
	if !isMarker(".syncroot") || !isMarker(".syncpart-1") || isMarker("a") {
		t.Fatal("isMarker")
	}
}
