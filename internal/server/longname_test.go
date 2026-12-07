package server

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// cssDecls joins the declarations of every rule whose selector list holds sel (comments and media blocks flattened).
func cssDecls(t *testing.T, sel string) string {
	t.Helper()
	b, _ := fs.ReadFile(webFS, "web/style.css")
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(string(b), "")
	var out []string
	for _, r := range regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`).FindAllStringSubmatch(css, -1) {
		for _, s := range strings.Split(r[1], ",") {
			if strings.TrimSpace(s) == sel {
				out = append(out, r[2])
			}
		}
	}
	return strings.Join(out, ";")
}

// A name with no break opportunity (a folder, directory or device name) wraps inside its own box instead of widening
// the page, the notification list or a dialog (WCAG 1.4.10: no horizontal scroll at 400 px).
func TestLongNamesWrapInsteadOfOverflowing(t *testing.T) {
	t.Parallel()
	for _, sel := range []string{".crumbs", ".grp-h a", "a.dn", ".tag.dev", ".stl .f"} {
		if d := cssDecls(t, sel); !strings.Contains(d, "overflow-wrap: anywhere") {
			t.Errorf("%s does not wrap a long name (overflow-wrap: anywhere)", sel)
		}
	}
	for _, sel := range []string{".field select", ".dlg-b select"} {
		if d := cssDecls(t, sel); !strings.Contains(d, "max-width: 100%") {
			t.Errorf("%s may grow to the width of its longest option", sel)
		}
	}
	if d := cssDecls(t, ".field"); !strings.Contains(d, "minmax(0, 1fr)") {
		t.Error(".field has a column that grows with its content")
	}
}
