package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// fakeAdmin plays the pages and handlers the verbs use. Every POST is recorded; refuse makes the POSTs answer 409
// with an error page.
type fakeAdmin struct {
	mu        sync.Mutex
	posts     map[string]url.Values
	devices   bool // device 3 "wsl" is listed
	mapped    bool // wsl maps folder 7 at /data
	folders   bool // folder 7 "projects" is listed
	keep      int
	tz        string
	window    int
	refuse    bool
	loggedOut bool // POSTs redirect to /login, as the server does when the session is gone
	pvCount   int
	failedTo  string // restore-dir failed count
	skipTo    string // restore-dir result tail naming the skipped paths ("&skipped=2&sk=a.log&sk=b.log"), "" for none
	extra     bool   // folder 8 is named "7" and device 4 is named "3"
	fname     string // folder 7 was renamed to this
	pending   bool   // an unused enrollment code of the name "phone" is listed
}

func newFakeAdmin() *fakeAdmin {
	return &fakeAdmin{posts: map[string]url.Values{}, devices: true, folders: true, keep: 30, window: 1, pvCount: 2, failedTo: "0"}
}

func (f *fakeAdmin) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.devices {
			w.Write([]byte(`<a class="dn" href="/devices/3">wsl</a>`))
		}
		if f.folders {
			name := "projects"
			if f.fname != "" {
				name = f.fname
			}
			fmt.Fprintf(w, `<a href="/folders/7" aria-describedby="wf7">%s</a>`, name)
		}
		if f.pending {
			w.Write([]byte(`<tr class="pend" data-pending="phone"><td><span class="dn">phone</span></td></tr>`))
		}
		if f.extra {
			w.Write([]byte(`<a href="/folders/8" aria-describedby="wf8">7</a><a class="dn" href="/devices/4">3</a>`))
		}
	})
	mux.HandleFunc("GET /devices/3", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.mapped {
			w.Write([]byte(`<tr data-folder="7" data-name="projects" data-path="/data" data-adopt="1">`))
		}
	})
	mux.HandleFunc("GET /settings", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		mode := `<input type="radio" name="tz_mode" value="browser" checked>`
		sel := `<select name="tz"><option value="UTC">UTC</option></select>`
		if f.tz != "" {
			mode = `<input type="radio" name="tz_mode" value="fixed" checked>`
			sel = fmt.Sprintf(`<select name="tz" aria-label="x"><option value="%s" selected>%s</option></select>`, f.tz, f.tz)
		}
		fmt.Fprintf(w, `%s%s<input type="number" name="keep_days" value="%d" min="1"><input type="number" name="window" value="%d" min="0">`, mode, sel, f.keep, f.window)
	})
	mux.HandleFunc("GET /folders/7/restore-preview", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.posts["preview?"+r.URL.RawQuery] = nil
		n := f.pvCount
		f.mu.Unlock()
		fmt.Fprintf(w, `<div class="preview-h" data-count="%d"><svg></svg><span></span></div><div class="first-n"><svg></svg><span>first record 2026-01-01</span></div><ul><li><span class="p">a &amp; b</span><span class="s changed">changed</span></li><li><span class="p">c</span><span class="s deleted">deleted</span></li></ul><div class="more-n">%d files</div>`, n, n)
	})
	post := func(redirect func(r *http.Request) string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			f.mu.Lock()
			defer f.mu.Unlock()
			r.ParseForm()
			f.posts[r.URL.Path] = r.PostForm
			if f.loggedOut {
				http.Redirect(w, r, "/login", http.StatusSeeOther)
				return
			}
			if f.refuse {
				w.WriteHeader(http.StatusConflict)
				w.Write([]byte(`<p class="err-msg">folder is mapped</p>`))
				return
			}
			switch r.URL.Path {
			case "/devices/3/revoke":
				f.devices = false
			case "/devices/pending/cancel":
				f.pending = false
			case "/devices/3/mapping":
				f.mapped = r.PostForm.Get("action") == "save"
			case "/folders/7/delete":
				f.folders = false
			case "/folders/7/rename":
				f.fname = r.PostForm.Get("name")
			case "/settings":
				f.keep, _ = atoi(r.PostForm.Get("keep_days"))
			case "/settings/timezone":
				f.tz = r.PostForm.Get("tz")
			case "/settings/window":
				f.window, _ = atoi(r.PostForm.Get("window"))
			}
			http.Redirect(w, r, redirect(r), http.StatusSeeOther)
		}
	}
	for _, p := range []string{"/devices/3/revoke", "/devices/pending/cancel", "/devices/3/mapping", "/folders/7/delete", "/folders/7/rename", "/settings", "/settings/timezone", "/settings/window", "/folders/7/writectl", "/folders/7/wc-ack", "/folders/7/restore"} {
		mux.HandleFunc("POST "+p, post(func(*http.Request) string { return "/x?file=a.txt" }))
	}
	mux.HandleFunc("POST /folders/new", post(func(*http.Request) string { return "/folders/9" }))
	mux.HandleFunc("POST /folders/7/restore-dir", post(func(*http.Request) string { return "/folders/7?restored=2&failed=" + f.failedTo + f.skipTo }))
	mux.HandleFunc("POST /devices/add", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		f.mu.Lock()
		f.posts[r.URL.Path] = r.PostForm
		f.mu.Unlock()
		w.Write([]byte(`<span class="code-big">ABCD-EFGH</span><code id="cmd-linux">kaze-syncc enroll https://h:1 ABCD-EFGH</code><code id="cmd-win">kaze-syncc.exe enroll https://h:1 ABCD-EFGH</code>`))
	})
	return mux
}

func atoi(s string) (int, error) { var n int; _, err := fmt.Sscan(s, &n); return n, err }

func runAdminFake(t *testing.T, f *fakeAdmin, args ...string) (int, string) {
	t.Helper()
	srv := httptest.NewTLSServer(f.handler())
	defer srv.Close()
	c := srv.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var b bytes.Buffer
	code := runAdmin(c, srv.URL, args, &b)
	return code, b.String()
}

func mustHave(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q in\n%s", w, out)
		}
	}
}

func TestAdminDryRunsSendNothing(t *testing.T) {
	for _, args := range [][]string{
		{"device-add", "-name", "newdev"}, {"device-revoke", "-device", "wsl"}, {"device-cancel", "-name", "phone"}, {"device-map", "-device", "wsl", "-folder", "projects", "-path", "/data"},
		{"folder-new", "-name", "fresh"}, {"folder-rename", "-folder", "projects", "-name", "projects-claude"}, {"folder-delete", "-folder", "projects"}, {"settings", "-keep-days", "10"},
		{"writectl", "-folder", "projects", "-mode", "single"}, {"wc-ack", "-folder", "7"}, {"restore", "-folder", "projects", "-version", "5"},
		{"restore", "-folder", "projects", "-path", "a", "-time", "2026-11-01 10:00"},
	} {
		f := newFakeAdmin()
		f.pending = true
		code, out := runAdminFake(t, f, args...)
		if code != 0 || !strings.Contains(out, "dry run") {
			t.Errorf("%v: code %d\n%s", args, code, out)
		}
		for p := range f.posts {
			if !strings.HasPrefix(p, "preview?") {
				t.Errorf("%v posted %s", args, p)
			}
		}
	}
}

func TestAdminDeviceAddRevokeMap(t *testing.T) {
	f := newFakeAdmin()
	code, out := runAdminFake(t, f, "device-add", "-name", "newdev", "-yes")
	mustHave(t, out, "ABCD-EFGH", "kaze-syncc enroll", "kaze-syncc.exe enroll")
	if code != 0 || f.posts["/devices/add"].Get("name") != "newdev" {
		t.Errorf("add: code %d\n%s", code, out)
	}
	code, out = runAdminFake(t, f, "device-map", "-device", "3", "-folder", "projects", "-path", "/data", "-adopt", "-yes")
	if p := f.posts["/devices/3/mapping"]; code != 0 || p.Get("action") != "save" || p.Get("path") != "/data" || p.Get("adopt") != "1" || p.Get("folder") != "7" {
		t.Errorf("map: code %d %v\n%s", code, p, out)
	}
	mustHave(t, out, "read back: wsl maps projects at /data")
	code, out = runAdminFake(t, f, "device-map", "-device", "wsl", "-folder", "7", "-unmap", "-yes")
	if code != 0 || f.mapped || f.posts["/devices/3/mapping"].Get("action") != "delete" {
		t.Errorf("unmap: code %d\n%s", code, out)
	}
	code, out = runAdminFake(t, f, "device-revoke", "-device", "wsl", "-yes")
	if code != 0 || f.devices {
		t.Errorf("revoke: code %d\n%s", code, out)
	}
	mustHave(t, out, "gone from the overview")
}

func TestAdminDeviceCancel(t *testing.T) {
	f := newFakeAdmin()
	f.pending = true
	code, out := runAdminFake(t, f, "device-cancel", "-name", "phone", "-yes")
	if code != 0 || f.pending || f.posts["/devices/pending/cancel"].Get("name") != "phone" {
		t.Errorf("cancel: code %d\n%s", code, out)
	}
	mustHave(t, out, "gone from the overview")
	// A name without a pending entry (a registered device, or a typo) is refused before anything is sent.
	for _, name := range []string{"wsl", "nobody", ""} {
		f = newFakeAdmin()
		f.pending = true
		code, out = runAdminFake(t, f, "device-cancel", "-name", name, "-yes")
		if code != 2 || f.posts["/devices/pending/cancel"] != nil {
			t.Errorf("-name %q: code %d\n%s", name, code, out)
		}
	}
	mustHave(t, out, "-name is needed")
}

func TestAdminFolders(t *testing.T) {
	f := newFakeAdmin()
	code, out := runAdminFake(t, f, "folder-new", "-name", "fresh", "-yes")
	mustHave(t, out, "id 9")
	if code != 0 || f.posts["/folders/new"].Get("name") != "fresh" {
		t.Errorf("new: code %d\n%s", code, out)
	}
	if code, out = runAdminFake(t, f, "folder-new", "-name", "projects", "-yes"); code != 2 || !strings.Contains(out, "already exists") {
		t.Errorf("dup: code %d\n%s", code, out)
	}
	if code, out = runAdminFake(t, f, "folder-delete", "-folder", "projects", "-yes"); code != 0 || f.folders {
		t.Errorf("delete: code %d\n%s", code, out)
	}
	f = newFakeAdmin()
	f.refuse = true
	if code, out = runAdminFake(t, f, "folder-delete", "-folder", "projects", "-yes"); code != 2 || !strings.Contains(out, "folder is mapped") {
		t.Errorf("refused: code %d\n%s", code, out)
	}
}

func TestAdminFolderRename(t *testing.T) {
	f := newFakeAdmin()
	code, out := runAdminFake(t, f, "folder-rename", "-folder", "projects", "-name", " projects-claude ", "-yes")
	mustHave(t, out, "read back: folder projects (id 7) is now \"projects-claude\"")
	if code != 0 || f.posts["/folders/7/rename"].Get("name") != "projects-claude" {
		t.Errorf("rename: code %d\n%s", code, out)
	}
	if code, out = runAdminFake(t, f, "folder-rename", "-folder", "7", "-name", "projects-claude", "-yes"); code != 0 || !strings.Contains(out, "nothing to do") {
		t.Errorf("same name: code %d\n%s", code, out)
	}
	f = newFakeAdmin()
	f.extra = true // folder 8 is named "7"
	for _, tc := range [][]string{
		{"-folder", "projects", "-name", "7"}, {"-folder", "projects", "-name", "8"}, {"-folder", "8", "-name", "projects"},
		{"-folder", "7", "-name", "x"}, {"-folder", "projects", "-name", ""}, {"-folder", "projects", "-name", "a\nb"}, {"-name", "x"},
	} {
		if code, out = runAdminFake(t, f, append([]string{"folder-rename"}, append(tc, "-yes")...)...); code != 2 || f.posts["/folders/7/rename"] != nil || f.posts["/folders/8/rename"] != nil {
			t.Errorf("%v: code %d\n%s", tc, code, out)
		}
	}
	f = newFakeAdmin()
	f.refuse = true
	if code, out = runAdminFake(t, f, "folder-rename", "-folder", "projects", "-name", "x", "-yes"); code != 2 {
		t.Errorf("refused: code %d\n%s", code, out)
	}
}

func TestAdminSettings(t *testing.T) {
	f := newFakeAdmin()
	code, out := runAdminFake(t, f, "settings")
	mustHave(t, out, "keep 30 days, time zone browser, write window 1 min", "nothing to change")
	if code != 0 {
		t.Errorf("code %d", code)
	}
	code, out = runAdminFake(t, f, "settings", "-keep-days", "7", "-tz", "Asia/Tokyo", "-window", "5", "-yes")
	if code != 0 || f.keep != 7 || f.tz != "Asia/Tokyo" || f.window != 5 {
		t.Errorf("code %d keep %d tz %q window %d\n%s", code, f.keep, f.tz, f.window, out)
	}
	mustHave(t, out, "versions older than 7 days are deleted at once", "read back: keep 7 days, time zone Asia/Tokyo, write window 5 min")
	for _, bad := range [][]string{{"-keep-days", "0"}, {"-keep-days", "9999"}, {"-window", "61"}, {"-tz", "../x"}} {
		if code, out := runAdminFake(t, newFakeAdmin(), append([]string{"settings"}, bad...)...); code != 2 {
			t.Errorf("%v: code %d\n%s", bad, code, out)
		}
	}
}

func TestAdminWritectlAndAck(t *testing.T) {
	f := newFakeAdmin()
	code, out := runAdminFake(t, f, "writectl", "-folder", "projects", "-path", "/docs/", "-mode", "exclusive", "-device", "wsl", "-yes")
	if p := f.posts["/folders/7/writectl"]; code != 0 || p.Get("path") != "docs" || p.Get("mode") != "exclusive" || p.Get("device") != "3" {
		t.Errorf("code %d %v\n%s", code, p, out)
	}
	if code, out = runAdminFake(t, newFakeAdmin(), "wc-ack", "-folder", "projects", "-yes"); code != 0 || !strings.Contains(out, "confirmed") {
		t.Errorf("ack: code %d\n%s", code, out)
	}
	for _, bad := range [][]string{{"-mode", "inherit"}, {"-mode", "exclusive", "-path", "a"}, {"-mode", "single", "-device", "wsl"}, {"-mode", "weird"}, {"-path", "a"}} {
		if code, out := runAdminFake(t, newFakeAdmin(), append([]string{"writectl", "-folder", "7"}, bad...)...); code != 2 {
			t.Errorf("%v: code %d\n%s", bad, code, out)
		}
	}
}

func TestAdminRestore(t *testing.T) {
	f := newFakeAdmin()
	code, out := runAdminFake(t, f, "restore", "-folder", "projects", "-path", "a", "-time", "2026-11-01 10:00")
	mustHave(t, out, "would change 2 file(s)", "a & b (changed)", "c (deleted)", "first record", "2 files", "dry run")
	if code != 0 || len(f.posts) != 1 {
		t.Errorf("preview: code %d posts %v", code, f.posts)
	}
	code, out = runAdminFake(t, f, "restore", "-folder", "projects", "-path", "a", "-time", "2026-11-01 10:00", "-yes")
	if p := f.posts["/folders/7/restore-dir"]; code != 0 || p.Get("time") != "2026-11-01 10:00" || p.Get("path") != "a" {
		t.Errorf("dir: code %d %v\n%s", code, p, out)
	}
	mustHave(t, out, "restored 2 file(s), 0 failed")
	// Files the exclusion rules cover are skipped by the server: the command lists them, and that is not a failure.
	f.skipTo = "&skipped=2&sk=a.log&sk=docs%2Fb.log"
	code, out = runAdminFake(t, f, "restore", "-folder", "projects", "-path", "a", "-time", "2026-11-01 10:00", "-yes")
	mustHave(t, out, "restored 2 file(s), 0 failed", "skipped 2 file(s) that the exclusion rules cover", "    a.log", "    docs/b.log")
	if code != 0 {
		t.Errorf("skipped restore: code %d", code)
	}
	f.skipTo = ""
	f.failedTo = "1"
	if code, _ = runAdminFake(t, f, "restore", "-folder", "7", "-time", "2026-11-01 10:00", "-yes"); code != 1 {
		t.Errorf("failed restore: code %d", code)
	}
	f = newFakeAdmin()
	f.pvCount = 0
	if code, out = runAdminFake(t, f, "restore", "-folder", "7", "-time", "2026-11-01 10:00", "-yes"); code != 0 || f.posts["/folders/7/restore-dir"] != nil || !strings.Contains(out, "nothing to restore") {
		t.Errorf("empty: code %d\n%s", code, out)
	}
	f = newFakeAdmin()
	code, out = runAdminFake(t, f, "restore", "-folder", "7", "-last", "-path", "gone.txt", "-yes")
	if code != 0 || f.posts["/folders/7/restore"].Get("path") != "gone.txt" || !strings.Contains(out, "restored a.txt") {
		t.Errorf("last: code %d\n%s", code, out)
	}
	if code, _ = runAdminFake(t, f, "restore", "-folder", "7", "-version", "4", "-yes"); code != 0 || f.posts["/folders/7/restore"].Get("version") != "4" {
		t.Errorf("version: code %d", code)
	}
	for _, bad := range [][]string{{}, {"-last", "-time", "x"}, {"-last"}, {"-version", "1", "-filter", "*"}} {
		if code, out := runAdminFake(t, newFakeAdmin(), append([]string{"restore", "-folder", "7"}, bad...)...); code != 2 {
			t.Errorf("%v: code %d\n%s", bad, code, out)
		}
	}
}

func TestAdminUnknownVerb(t *testing.T) {
	if code, out := runAdminFake(t, newFakeAdmin(), "nope"); code != 2 || !strings.Contains(out, "device-add") {
		t.Errorf("code %d\n%s", code, out)
	}
	if code, _ := runAdminFake(t, newFakeAdmin(), "device-add", "-name", "bad name!", "-yes"); code != 2 {
		t.Errorf("bad name accepted")
	}
}

// A numeric reference that is one folder's id and another folder's name is ambiguous: no verb may pick either.
func TestAdminAmbiguousRefs(t *testing.T) {
	f := newFake2()
	for _, args := range [][]string{
		{"folder-delete", "-folder", "7", "-yes"},
		{"device-map", "-device", "wsl", "-folder", "7", "-path", "/d", "-yes"},
		{"device-revoke", "-device", "3", "-yes"},
	} {
		code, out := runAdminFake(t, f, args...)
		if code != 2 || !strings.Contains(out, "ambiguous") || len(f.posts) != 0 {
			t.Errorf("%v: code %d posts %v\n%s", args, code, f.posts, out)
		}
	}
	// the unambiguous spellings still work
	if code, out := runAdminFake(t, f, "folder-delete", "-folder", "projects", "-yes"); code != 0 || f.posts["/folders/7/delete"] == nil {
		t.Errorf("by name: code %d\n%s", code, out)
	}
}

// newFake2 lists folder 7 "projects" and an unmapped folder named "7" (id 8); device 3 "wsl" and a device named "3".
func newFake2() *fakeAdmin {
	f := newFakeAdmin()
	f.extra = true
	return f
}

// A POST answered by a redirect to /login (the session is gone) is no success.
func TestAdminSessionGone(t *testing.T) {
	f := newFakeAdmin()
	f.loggedOut = true
	code, out := runAdminFake(t, f, "folder-new", "-name", "fresh", "-yes")
	if code != 2 || !strings.Contains(out, "session is gone") || strings.Contains(out, "id 9") {
		t.Errorf("code %d\n%s", code, out)
	}
}
