package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"debug/pe"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Source file metadata must not leak into release archives.
func TestArchiveReproducible(t *testing.T) {
	dir := t.TempDir()
	names := []string{"a", "b"}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, linux := range []bool{true, false} {
		first := filepath.Join(dir, "first")
		second := filepath.Join(dir, "second")
		if err := pack(first, dir, names, linux); err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			path := filepath.Join(dir, name)
			if err := os.Chmod(path, 0777); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, time.Now(), time.Now()); err != nil {
				t.Fatal(err)
			}
		}
		if err := pack(second, dir, names, linux); err != nil {
			t.Fatal(err)
		}
		a, err := os.ReadFile(first)
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(second)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(a, b) {
			t.Fatalf("linux=%v: archive changed with source metadata", linux)
		}
		if linux {
			gz, err := gzip.NewReader(bytes.NewReader(a))
			if err != nil {
				t.Fatal(err)
			}
			tr := tar.NewReader(gz)
			for _, name := range names {
				h, err := tr.Next()
				if err != nil {
					t.Fatal(err)
				}
				if h.Name != name || h.Mode != 0755 || h.Uid != 0 || h.Gid != 0 || !h.ModTime.Equal(archiveTime) {
					t.Fatalf("unexpected tar header: %+v", h)
				}
			}
			if _, err := tr.Next(); err != io.EOF {
				t.Fatalf("tar end: %v", err)
			}
			gz.Close()
		} else {
			zr, err := zip.NewReader(bytes.NewReader(a), int64(len(a)))
			if err != nil {
				t.Fatal(err)
			}
			if len(zr.File) != len(names) {
				t.Fatal("unexpected zip entry count")
			}
			for i, f := range zr.File {
				if f.Name != names[i] || f.Mode().Perm() != 0755 || !f.Modified.Equal(archiveTime) {
					t.Fatalf("unexpected zip header: %+v", f.FileHeader)
				}
			}
		}
	}
}

func TestPruneDist(t *testing.T) {
	dist := t.TempDir()
	for _, n := range []string{"v0.7.1", "v0.7.4", "v0.7.5", "v0.7.10", "v0.7.9", "0.7.11", "notes", ".release-x"} {
		if err := os.MkdirAll(filepath.Join(dist, n), 0755); err != nil {
			t.Fatal(err)
		}
	}
	pruneDist(dist, func(tag string) bool { return tag != "v0.7.4" })
	var got []string
	entries, _ := os.ReadDir(dist)
	for _, e := range entries {
		got = append(got, e.Name())
	}
	want := ".release-x 0.7.11 notes v0.7.10 v0.7.4"
	if strings.Join(got, " ") != want {
		t.Fatalf("got %v, want %s", got, want)
	}
}

// The Windows client carries no 32 MiB entropy array (noEntropy): it is committed, and resident once an outside reader
// touches the image, in an agent whose goal is a working set below 64 MB.
// Over 100 ms (serial run, about 0.25 s): only a real cross-compile of the Windows client shows the section sizes.
func TestWindowsClientHasNoEntropyArray(t *testing.T) {
	source, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	stage := t.TempDir()
	if err := goBuild(source, stage, "windows", "kaze-syncc", "kaze-syncc.exe", "-s -w -buildid="); err != nil {
		t.Fatal(err)
	}
	f, err := pe.Open(filepath.Join(stage, "kaze-syncc.exe"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, s := range f.Sections {
		if s.VirtualSize > 8<<20 {
			t.Fatalf("section %s is %d MiB; the entropy array of crypto/internal/fips140/drbg is back (a new Go version moved its file: update overlayFor)", s.Name, s.VirtualSize>>20)
		}
	}
}

// A pre-release VERSION is refused at the start, before any binary is built.
func TestReleaseRefusesPrereleaseVersion(t *testing.T) {
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "internal/version"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "internal/version/VERSION"), []byte("1.2.3-rc1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := release(src, filepath.Join(t.TempDir(), "out"))
	if err == nil || !strings.Contains(err.Error(), "invalid VERSION") {
		t.Fatalf("want an invalid VERSION error before building, got %v", err)
	}
}
