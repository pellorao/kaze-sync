package main

import (
	"bytes"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// fakeRules plays the overview, a folder page with its rule box, the preview and the save.
type fakeRules struct {
	mu      sync.Mutex
	rules   string
	hits    int
	resync  int // files the preview says sync again; -1: the preview does not say
	posts   []url.Values
	saved   int
	refuse  int  // status the preview answers, 0 for 200
	changed bool // the save finds other files than the preview did
}

func (f *fakeRules) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<tr><td><span class="fname fo"><a href="/folders/7" aria-describedby="wf7">projects</a></span></td></tr>`))
	})
	box := func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		fmt.Fprintf(w, `<div class="ruleedit"><textarea class="code" name="rules" rows="12" spellcheck="false">%s</textarea></div>`, html.EscapeString(f.rules))
	}
	mux.HandleFunc("GET /folders/7", box)
	mux.HandleFunc("GET /settings", box)
	preview := func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		r.ParseForm()
		f.posts = append(f.posts, r.PostForm)
		if f.refuse != 0 {
			http.Error(w, "bad", f.refuse)
			return
		}
		attr := ""
		if f.resync >= 0 {
			attr = fmt.Sprintf(` data-resync="%d"`, f.resync)
		}
		fmt.Fprintf(w, `<div class="preview hits"%s><div class="preview-h danger" data-hits="%d"></div><ul><li><span class="p">a/b &amp; c</span></li></ul><div class="more-n">%d files</div><input type="hidden" name="confirm" value="tok1"></div>`, attr, f.hits, f.hits)
	}
	mux.HandleFunc("POST /folders/7/rules/preview", preview)
	mux.HandleFunc("POST /rules/preview", preview)
	save := func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		r.ParseForm()
		f.posts = append(f.posts, r.PostForm)
		if r.PostForm.Get("confirm") != "tok1" || f.changed {
			w.WriteHeader(http.StatusConflict)
			return
		}
		f.rules = r.PostForm.Get("rules")
		f.saved++
		http.Redirect(w, r, fmt.Sprintf("/folders/7?ok=rules&removed=%d", f.hits), http.StatusSeeOther)
	}
	mux.HandleFunc("POST /folders/7/rules", save)
	mux.HandleFunc("POST /rules", save)
	return mux
}

func runRulesFake(t *testing.T, f *fakeRules, o rulesOpts) (int, string) {
	t.Helper()
	srv := httptest.NewTLSServer(f.handler())
	defer srv.Close()
	c := srv.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var b bytes.Buffer
	code := runRules(c, srv.URL, o, &b)
	return code, b.String()
}

func TestAppendRules(t *testing.T) {
	got, added := appendRules("a\nb", []string{"b", "c", "  ", "c", "d\r\n"})
	if got != "a\nb\nc\nd" || strings.Join(added, ",") != "c,d" {
		t.Errorf("%q %v", got, added)
	}
	if got, _ := appendRules("", []string{"x"}); got != "x" {
		t.Errorf("%q", got)
	}
}

func TestRulesDryRun(t *testing.T) {
	f := &fakeRules{rules: "node_modules/\n", hits: 3}
	code, out := runRulesFake(t, f, rulesOpts{On: true, Folder: "projects", Add: []string{"/.tmp/"}})
	if code != 0 || f.saved != 0 || len(f.posts) != 1 || f.posts[0].Get("rules") != "node_modules/\n/.tmp/" {
		t.Fatalf("code %d posts %v\n%s", code, f.posts, out)
	}
	for _, w := range []string{"+ /.tmp/", "would delete 3 file(s)", "a/b & c", "dry run"} {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q in\n%s", w, out)
		}
	}
}

func TestRulesApply(t *testing.T) {
	f := &fakeRules{rules: "x", hits: 2}
	code, out := runRulesFake(t, f, rulesOpts{On: true, Folder: "7", Add: []string{"y", "z"}, Apply: true})
	if code != 0 || f.saved != 1 || f.rules != "x\ny\nz" || f.posts[1].Get("confirm") != "tok1" || !strings.Contains(out, "deleted 2 file(s)") || !strings.Contains(out, "read back") {
		t.Errorf("code %d rules %q\n%s", code, f.rules, out)
	}
	// global rules take the other route
	f = &fakeRules{rules: "", hits: 0}
	if code, out := runRulesFake(t, f, rulesOpts{On: true, Global: true, Add: []string{"g"}, Apply: true}); code != 0 || f.rules != "g" {
		t.Errorf("code %d rules %q\n%s", code, f.rules, out)
	}
}

func TestRulesRefusals(t *testing.T) {
	f := &fakeRules{rules: "x"}
	if code, out := runRulesFake(t, f, rulesOpts{On: true, Folder: "projects", Add: []string{"x"}, Apply: true}); code != 0 || !strings.Contains(out, "nothing to change") || len(f.posts) != 0 {
		t.Errorf("duplicate: code %d\n%s", code, out)
	}
	f = &fakeRules{rules: "x", refuse: 400}
	if code, out := runRulesFake(t, f, rulesOpts{On: true, Folder: "projects", Add: []string{"[bad"}, Apply: true}); code != 2 || f.saved != 0 || !strings.Contains(out, "refused the new rule text") {
		t.Errorf("bad rule: code %d\n%s", code, out)
	}
	f = &fakeRules{rules: "x", hits: 1, changed: true}
	if code, out := runRulesFake(t, f, rulesOpts{On: true, Folder: "projects", Add: []string{"y"}, Apply: true}); code != 2 || f.saved != 0 || !strings.Contains(out, "changed since the preview") {
		t.Errorf("changed: code %d\n%s", code, out)
	}
	for name, o := range map[string]rulesOpts{
		"none": {On: true, Add: []string{"a"}}, "both": {On: true, Folder: "1", Global: true, Add: []string{"a"}}, "no add": {On: true, Global: true},
		"unknown": {On: true, Folder: "nope", Add: []string{"a"}},
	} {
		if code, out := runRulesFake(t, &fakeRules{}, o); code != 2 {
			t.Errorf("%s: code %d\n%s", name, code, out)
		}
	}
}

func TestRemoveRules(t *testing.T) {
	got, gone, missing := removeRules("a\nb\nc\nb", []string{"b", "x", "c\r\n", "  "})
	if got != "a" || strings.Join(gone, ",") != "b,c" || strings.Join(missing, ",") != "x" {
		t.Errorf("%q %v %v", got, gone, missing)
	}
}

func TestRulesRemoveDryRun(t *testing.T) {
	f := &fakeRules{rules: "a\n/old-build/\nc\n", hits: 0, resync: 12}
	code, out := runRulesFake(t, f, rulesOpts{On: true, Folder: "projects", Remove: []string{"/old-build/"}})
	if code != 0 || f.saved != 0 || len(f.posts) != 1 || f.posts[0].Get("rules") != "a\nc" {
		t.Fatalf("code %d posts %v\n%s", code, f.posts, out)
	}
	for _, w := range []string{"- /old-build/", "would delete 0 file(s)", "sync again: 12 file(s)", "dry run"} {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q in\n%s", w, out)
		}
	}
}

func TestRulesRemoveApply(t *testing.T) {
	f := &fakeRules{rules: "a\nb\nc", resync: 3}
	code, out := runRulesFake(t, f, rulesOpts{On: true, Global: true, Remove: []string{"b"}, Add: []string{"d"}, Apply: true})
	if code != 0 || f.saved != 1 || f.rules != "a\nc\nd" || f.posts[1].Get("confirm") != "tok1" || !strings.Contains(out, "sync again: 3 file(s)") || !strings.Contains(out, "read back") {
		t.Errorf("code %d rules %q\n%s", code, f.rules, out)
	}
}

func TestRulesRemoveRefusals(t *testing.T) {
	// a line that is not in the rules is reported and, with nothing else to do, nothing is sent
	f := &fakeRules{rules: "a", resync: 1}
	code, out := runRulesFake(t, f, rulesOpts{On: true, Folder: "projects", Remove: []string{"zz"}, Apply: true})
	if code != 0 || len(f.posts) != 0 || f.saved != 0 || !strings.Contains(out, "not in the rules: zz") || !strings.Contains(out, "nothing to change") {
		t.Errorf("missing line: code %d\n%s", code, out)
	}
	// a server that does not report the count is said so, never read as zero
	f = &fakeRules{rules: "a\nb", resync: -1}
	if code, out := runRulesFake(t, f, rulesOpts{On: true, Folder: "projects", Remove: []string{"b"}}); code != 0 || !strings.Contains(out, "did not say how many") {
		t.Errorf("no count: code %d\n%s", code, out)
	}
	// the same line in -add and -remove is a mistake
	if code, out := runRulesFake(t, &fakeRules{rules: "a"}, rulesOpts{On: true, Folder: "projects", Remove: []string{"a"}, Add: []string{"a"}}); code != 2 || !strings.Contains(out, "both -add and -remove") {
		t.Errorf("both: code %d\n%s", code, out)
	}
}

func TestFolderIDAmbiguous(t *testing.T) {
	ov := `<a href="/folders/7">projects</a><a href="/folders/8">7</a>`
	if id, err := folderID(ov, "7"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Errorf("7: %q %v", id, err)
	}
	if id, err := folderID(ov, "projects"); err != nil || id != "7" {
		t.Errorf("projects: %q %v", id, err)
	}
	if id, err := folderID(`<a href="/folders/7">projects</a><a href="/folders/8">07</a>`, "7"); err == nil {
		t.Errorf("07: %q", id)
	}
	if id, err := folderID(ov, "9"); err != nil || id != "9" { // not listed: the number as given
		t.Errorf("9: %q %v", id, err)
	}
}

// Removing the last line after a blank line leaves a trailing newline in the sent text; the server stores it
// trimmed, and the read-back must not report that as a failed save.
func TestRulesRemoveLastAfterBlankLine(t *testing.T) {
	f := &fakeRules{rules: "build/\n\n*.log", resync: 0}
	code, out := runRulesFake(t, f, rulesOpts{On: true, Global: true, Remove: []string{"*.log"}, Apply: true})
	if code != 0 || f.saved != 1 || !strings.Contains(out, "read back: the saved rules are the new text") {
		t.Errorf("code %d rules %q\n%s", code, f.rules, out)
	}
}
