package ignore

import (
	"math/rand/v2"
	"strings"
	"testing"
)

// The cached matcher answers exactly what Matcher.ExcludedPath answers, for rule sets with negations, directory-only
// and anchored rules, and for paths with odd shapes (empty components, a leading slash).
func TestCachedMatchesExcludedPath(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 11))
	names := []string{"a", "b", "build", "x.log", "", "Docs"}
	pieces := []string{"a", "b", "build", "*.log", "build/", "a/b", "!b", "!a/", "/a", "**/b", "a/**", "!build/x.log", "*", "!*.log"}
	for round := 0; round < 40; round++ {
		var lines []string
		for i, n := 0, 1+rng.IntN(5); i < n; i++ {
			lines = append(lines, pieces[rng.IntN(len(pieces))])
		}
		m, _ := Compile(lines, round%2 == 1)
		c := m.Cached()
		for i := 0; i < 150; i++ {
			parts := make([]string, 1+rng.IntN(5))
			for j := range parts {
				parts[j] = names[rng.IntN(len(names))]
			}
			p := strings.Join(parts, "/")
			isDir := rng.IntN(2) == 0
			if got, want := c.ExcludedPath(p, isDir), m.ExcludedPath(p, isDir); got != want {
				t.Fatalf("rules %q path %q isDir %v: cached %v, ExcludedPath %v", lines, p, isDir, got, want)
			}
		}
	}
}

// A directory is judged once for all the files below it.
func TestCachedJudgesADirectoryOnce(t *testing.T) {
	m, _ := Compile([]string{"build/"}, false)
	c := m.Cached()
	for _, p := range []string{"build/a", "build/b", "build/sub/c", "src/a"} {
		c.ExcludedPath(p, false)
	}
	if len(c.dirs) != 3 { // build, build/sub, src
		t.Fatalf("%d directories cached, want 3: %v", len(c.dirs), c.dirs)
	}
}
