// Command release builds the Linux and Windows release archives without downloading modules.
// Run from the repository root: go run ./tools/release.
package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var archiveTime = time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)

func main() {
	source := flag.String("source", ".", "source tree (also supports an exported tag)")
	out := flag.String("out", "", "output directory (default: <source>/dist/<version>)")
	flag.Parse()
	if err := release(*source, *out); err != nil {
		fmt.Fprintln(os.Stderr, "release:", err)
		os.Exit(1)
	}
}

func release(source, out string) error {
	source, err := filepath.Abs(source)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(source, "internal/version/VERSION"))
	if err != nil {
		return err
	}
	version := strings.TrimSpace(string(data))
	if !regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`).MatchString(version) {
		return fmt.Errorf("invalid VERSION: %q", version)
	}
	prune := out == ""
	if out == "" {
		out = filepath.Join(source, "dist", version)
	}
	out, err = filepath.Abs(out)
	if err != nil {
		return err
	}
	agent, err := agentVersion(source)
	if err != nil {
		return err
	}
	// The stage sits next to the output directory so that publishing is a rename, not a second copy.
	if err := os.MkdirAll(filepath.Dir(out), 0755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(out), ".release-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	var archives []string
	for _, target := range []string{"linux", "windows"} {
		var names []string
		for _, binary := range []string{"kaze-syncd", "kaze-syncc", "kaze-syncc-agent"} {
			if target == "windows" && binary == "kaze-syncd" || target == "linux" && binary == "kaze-syncc-agent" {
				continue
			}
			pkg := binary
			ldflags := "-s -w -buildid="
			if binary == "kaze-syncc-agent" {
				pkg = "kaze-syncc"
				ldflags += " -H=windowsgui"
			}
			name := binary
			if target == "windows" {
				name += ".exe"
			}
			if err := goBuild(source, stage, target, pkg, name, ldflags); err != nil {
				return err
			}
			names = append(names, name)
		}
		sort.Strings(names)
		name := "kaze-sync-" + version + "-" + target + "-amd64"
		if target == "linux" {
			name += ".tar.gz"
		} else {
			name += ".zip"
		}
		if err := pack(filepath.Join(stage, name), stage, names, target == "linux"); err != nil {
			return err
		}
		archives = append(archives, name)
	}
	if err := goBuild(source, stage, "windows", "kaze-sync-setup", "kaze-sync-setup.exe", "-s -w -buildid="); err != nil {
		return err
	}
	for name, want := range map[string]uint16{"kaze-syncc-agent.exe": subsystemGUI, "kaze-syncc.exe": subsystemConsole, "kaze-sync-setup.exe": subsystemConsole} {
		if err := checkSubsystem(filepath.Join(stage, name), want); err != nil {
			return err
		}
	}
	var b binaries
	for name, dst := range map[string]*[]byte{"kaze-syncd": &b.Syncd, "kaze-syncc": &b.Syncc, "kaze-syncc.exe": &b.WinSyncc, "kaze-syncc-agent.exe": &b.WinAgent, "kaze-sync-setup.exe": &b.WinSetup} {
		if *dst, err = os.ReadFile(filepath.Join(stage, name)); err != nil {
			return err
		}
	}
	files, err := buildInstallers(version, agent, b)
	if err != nil {
		return err
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(stage, name), data, 0644); err != nil {
			return err
		}
		archives = append(archives, name)
	}
	sort.Strings(archives)
	var sums strings.Builder
	for _, name := range archives {
		f, err := os.Open(filepath.Join(stage, name))
		if err != nil {
			return err
		}
		h := sha256.New()
		_, err = io.Copy(h, f)
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		fmt.Fprintf(&sums, "%x  %s\n", h.Sum(nil), name)
	}
	if err := os.WriteFile(filepath.Join(stage, "SHA256SUMS"), []byte(sums.String()), 0644); err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0755); err != nil {
		return err
	}
	for _, name := range append(archives, "SHA256SUMS") {
		if err := os.Rename(filepath.Join(stage, name), filepath.Join(out, name)); err != nil {
			return err
		}
	}
	fmt.Println("Packages:", out)
	fmt.Printf("gh release create %s --verify-tag --notes-file %s", shellQuote(version), shellQuote(filepath.Join(source, "RELEASE-NOTES.md")))
	for _, name := range append(archives, "SHA256SUMS") {
		fmt.Print(" ", shellQuote(filepath.Join(out, name)))
	}
	fmt.Println()
	if prune {
		pruneDist(filepath.Dir(out), func(tag string) bool { return onGitHub(source, tag) })
	}
	return nil
}

// keepDist is how many of the newest dist/X.Y.Z (or older dist/vX.Y.Z) directories a release keeps.
const keepDist = 2

var distDirRE = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)$`)

// pruneDist removes all but the newest keepDist dist/X.Y.Z (or older dist/vX.Y.Z) directories, except
// those whose release is not on GitHub (published reports whether it is):
// those are kept and named so the maintainer can upload them first.
func pruneDist(dist string, published func(tag string) bool) {
	entries, err := os.ReadDir(dist)
	if err != nil {
		return
	}
	type ver struct {
		name string
		n    [3]int
	}
	var vs []ver
	for _, e := range entries {
		m := distDirRE.FindStringSubmatch(e.Name())
		if m == nil || !e.IsDir() {
			continue
		}
		v := ver{name: e.Name()}
		for i := range v.n {
			v.n[i], _ = strconv.Atoi(m[i+1])
		}
		vs = append(vs, v)
	}
	sort.Slice(vs, func(i, j int) bool {
		for k := range vs[i].n {
			if vs[i].n[k] != vs[j].n[k] {
				return vs[i].n[k] > vs[j].n[k]
			}
		}
		return false
	})
	for i := keepDist; i < len(vs); i++ {
		if !published(vs[i].name) {
			fmt.Printf("Kept dist/%s: no GitHub release found (upload it, then delete the directory)\n", vs[i].name)
			continue
		}
		if err := os.RemoveAll(filepath.Join(dist, vs[i].name)); err != nil {
			fmt.Fprintln(os.Stderr, "release: prune:", err)
			continue
		}
		fmt.Println("Removed old dist/" + vs[i].name)
	}
}

// onGitHub reports whether the release for tag exists; any failure (no gh, no network) counts as no.
func onGitHub(source, tag string) bool {
	cmd := exec.Command("gh", "release", "view", tag)
	cmd.Dir = source
	return cmd.Run() == nil
}

// noEntropy replaces the FIPS 140-3 entropy source of the Go standard library (crypto/internal/fips140/drbg). That
// file declares a 32 MiB zero-filled array, which in a Windows program is committed at start (Private Bytes) and
// becomes resident, whole, as soon as something reads the image (a scanner, an installer upgrade: 32 MiB of the
// 60 MiB working set of the agent, 2026-12-10). The programs never run in FIPS mode (GODEBUG=fips140), the only
// user of the array.
const noEntropy = `package drbg

func getEntropy() *[SeedSize]byte {
	panic("FIPS 140-3 entropy generation is not built into kaze-sync")
}
`

// overlayFor writes the overlay file that swaps the standard library file for noEntropy, in a new directory the
// caller removes.
func overlayFor() (overlay, dir string, err error) {
	goroot, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		return "", "", err
	}
	if dir, err = os.MkdirTemp("", "release-overlay-"); err != nil {
		return "", "", err
	}
	stub := filepath.Join(dir, "entropy.go")
	target := filepath.Join(strings.TrimSpace(string(goroot)), "src", "crypto", "internal", "fips140", "drbg", "entropy_fips140.go")
	js := fmt.Sprintf(`{"Replace":{%q:%q}}`, target, stub)
	if err = os.WriteFile(stub, []byte(noEntropy), 0o644); err == nil {
		overlay = filepath.Join(dir, "overlay.json")
		err = os.WriteFile(overlay, []byte(js), 0o644)
	}
	return overlay, dir, err
}

func goBuild(source, stage, target, pkg, name, ldflags string) error {
	fmt.Printf("Building %s/amd64 %s\n", target, name)
	args := []string{"build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-ldflags", ldflags, "-o", filepath.Join(stage, name), "./cmd/" + pkg}
	if target == "windows" {
		overlay, dir, err := overlayFor()
		if dir != "" {
			defer os.RemoveAll(dir)
		}
		if err != nil {
			return err
		}
		args = append([]string{"build", "-overlay", overlay}, args[1:]...)
	}
	cmd := exec.Command("go", args...)
	cmd.Dir = source
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+target, "GOARCH=amd64", "GOAMD64=v1", "GOFLAGS=", "GOEXPERIMENT=", "GOWORK=off", "GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("build %s: %w", name, err)
	}
	return nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func pack(path, dir string, names []string, linux bool) (err error) {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() {
		if e := f.Close(); err == nil {
			err = e
		}
	}()
	var tw *tar.Writer
	var zw *zip.Writer
	if linux {
		gz := gzip.NewWriter(f) // Zero timestamp, empty name and fixed OS byte.
		defer func() {
			if e := gz.Close(); err == nil {
				err = e
			}
		}()
		tw = tar.NewWriter(gz)
		defer func() {
			if e := tw.Close(); err == nil {
				err = e
			}
		}()
	} else {
		zw = zip.NewWriter(f)
		defer func() {
			if e := zw.Close(); err == nil {
				err = e
			}
		}()
	}
	for _, name := range names {
		if err := packFile(tw, zw, filepath.Join(dir, name), name); err != nil {
			return err
		}
	}
	return nil
}

func packFile(tw *tar.Writer, zw *zip.Writer, path, name string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	var w io.Writer
	if tw != nil {
		err = tw.WriteHeader(&tar.Header{Name: name, Mode: 0755, Size: info.Size(), ModTime: archiveTime, Typeflag: tar.TypeReg, Format: tar.FormatUSTAR})
		w = tw
	} else {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		h.SetModTime(archiveTime)
		h.SetMode(0755)
		w, err = zw.CreateHeader(h)
	}
	if err != nil {
		return err
	}
	_, err = io.Copy(w, f)
	return err
}
