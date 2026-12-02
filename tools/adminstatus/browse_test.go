package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeBrowse adds the push endpoints and the folder page to the fake admin server. The folder page answers with
// fragments captured from the real server's templates (testdata/).
type fakeBrowse struct {
	*fakeAdmin
	pmu     sync.Mutex
	subs    []string // ids on the list
	calls   []string // "path id" of every push POST
	status  int      // /push/test answers this push status
	refuse  bool
	noLogin bool
}

func (b *fakeBrowse) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", b.fakeAdmin.handler())
	fixture := func(name string) string {
		raw, err := os.ReadFile("testdata/" + name + ".html")
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	mux.HandleFunc("GET /folders/7", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case q.Get("file") == "a.txt":
			w.Write([]byte(fixture("versions-a")))
		case q.Get("file") == "sub/b.txt":
			w.Write([]byte(fixture("versions-b")))
		case q.Get("file") != "":
			w.Write([]byte(fixture("versions-none")))
		case q.Get("dir") == "sub" && q.Get("deleted") == "1":
			w.Write([]byte(fixture("ls-sub-deleted")))
		default:
			w.Write([]byte(fixture("ls-root")))
		}
	})
	mux.HandleFunc("GET /push/subscriptions", func(w http.ResponseWriter, r *http.Request) {
		b.pmu.Lock()
		defer b.pmu.Unlock()
		var rows []string
		for _, id := range b.subs {
			rows = append(rows, `{"id":"`+id+`","browser":"Firefox","gone":true,"last":{"status":410,"at":1,"err":"gone"}}`)
		}
		w.Write([]byte(`{"available":true,"mode":"ca","subs":[` + strings.Join(rows, ",") + `]}`))
	})
	push := func(w http.ResponseWriter, r *http.Request) string {
		var req struct{ ID string }
		json.NewDecoder(r.Body).Decode(&req)
		b.pmu.Lock()
		b.calls = append(b.calls, r.URL.Path+" "+req.ID)
		b.pmu.Unlock()
		if b.refuse {
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"error":"login"}`))
			return ""
		}
		return req.ID
	}
	mux.HandleFunc("POST /push/unsubscribe", func(w http.ResponseWriter, r *http.Request) {
		id := push(w, r)
		if id == "" {
			return
		}
		b.pmu.Lock()
		defer b.pmu.Unlock()
		var keep []string
		for _, s := range b.subs {
			if s != id {
				keep = append(keep, s)
			}
		}
		b.subs = keep
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /push/test", func(w http.ResponseWriter, r *http.Request) {
		if push(w, r) != "" {
			w.Write([]byte(`{"status":` + itoa(b.status) + `,"ms":12,"err":""}`))
		}
	})
	return mux
}

func itoa(n int) string { return strconv.Itoa(n) }

func runBrowse(t *testing.T, b *fakeBrowse, args ...string) (int, string) {
	t.Helper()
	srv := httptest.NewTLSServer(b.handler(t))
	defer srv.Close()
	c := srv.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var out bytes.Buffer
	code := runAdmin(c, srv.URL, args, &out)
	return code, out.String()
}

func newBrowse() *fakeBrowse {
	return &fakeBrowse{fakeAdmin: newFakeAdmin(), subs: []string{"s1", "s2"}, status: 201}
}

func TestPushDelDryRunThenYes(t *testing.T) {
	b := newBrowse()
	code, out := runBrowse(t, b, "push-del", "-sub", "s1")
	mustHave(t, out, "would delete notification subscription s1 (Firefox, gone", "dry run")
	if code != 0 || len(b.calls) != 0 || len(b.subs) != 2 {
		t.Errorf("dry run changed something: code %d calls %v subs %v", code, b.calls, b.subs)
	}
	code, out = runBrowse(t, b, "push-del", "-sub", "s1", "-yes")
	mustHave(t, out, "read back: the subscription is gone")
	if code != 0 || len(b.subs) != 1 || b.subs[0] != "s2" || len(b.calls) != 1 || b.calls[0] != "/push/unsubscribe s1" {
		t.Errorf("code %d calls %v subs %v\n%s", code, b.calls, b.subs, out)
	}
}

func TestPushRefusalsAndUnknown(t *testing.T) {
	b := newBrowse()
	if code, out := runBrowse(t, b, "push-del", "-sub", "nope", "-yes"); code != 2 || !strings.Contains(out, `no notification subscription "nope"`) || len(b.calls) != 0 {
		t.Errorf("unknown: code %d\n%s", code, out)
	}
	if code, out := runBrowse(t, b, "push-del", "-yes"); code != 2 || !strings.Contains(out, "-sub is needed") {
		t.Errorf("no sub: code %d\n%s", code, out)
	}
	b.refuse = true
	if code, out := runBrowse(t, b, "push-del", "-sub", "s1", "-yes"); code != 2 || !strings.Contains(out, "the session is gone") {
		t.Errorf("401: code %d\n%s", code, out)
	}
	if code, out := runBrowse(t, b, "push-test", "-sub", "s1", "-yes"); code != 2 || !strings.Contains(out, "the session is gone") {
		t.Errorf("test 401: code %d\n%s", code, out)
	}
}

func TestPushTest(t *testing.T) {
	b := newBrowse()
	code, out := runBrowse(t, b, "push-test", "-sub", "s2")
	if code != 0 || len(b.calls) != 0 || !strings.Contains(out, "dry run") {
		t.Errorf("dry run: code %d calls %v\n%s", code, b.calls, out)
	}
	code, out = runBrowse(t, b, "push-test", "-sub", "s2", "-yes")
	mustHave(t, out, "push service status 201 in 12 ms")
	if code != 0 || len(b.calls) != 1 || b.calls[0] != "/push/test s2" {
		t.Errorf("code %d calls %v\n%s", code, b.calls, out)
	}
	b.status = 410
	if code, out = runBrowse(t, b, "push-test", "-sub", "s2", "-yes"); code != 1 || !strings.Contains(out, "status 410") {
		t.Errorf("410: code %d\n%s", code, out)
	}
}

func TestVersions(t *testing.T) {
	code, out := runBrowse(t, newBrowse(), "versions", "-folder", "projects", "-path", "a.txt")
	mustHave(t, out, "restore -folder projects -version ID")
	if code != 0 {
		t.Fatalf("code %d\n%s", code, out)
	}
	rows, err := parseVersions(readFixture(t, "versions-a"))
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows %v err %v", rows, err)
	}
	if rows[0].State != "current" || rows[0].ID != "" || rows[0].Size != "11 B" {
		t.Errorf("current row %+v", rows[0])
	}
	if rows[1].ID == "" || rows[1].State != "" || rows[1].Device != "dev" {
		t.Errorf("old row %+v", rows[1])
	}
	mustHave(t, out, "id "+rows[1].ID, "current")
	rows, _ = parseVersions(readFixture(t, "versions-b"))
	if len(rows) != 2 || rows[0].State != "current, deleted" || rows[1].ID == "" {
		t.Errorf("deleted file rows %+v", rows)
	}
	code, out = runBrowse(t, newBrowse(), "versions", "-folder", "7", "-path", "zzz")
	mustHave(t, out, "no history for this file")
	if code != 0 {
		t.Errorf("none: code %d", code)
	}
	if code, out = runBrowse(t, newBrowse(), "versions", "-folder", "7"); code != 2 || !strings.Contains(out, "-path") {
		t.Errorf("no path: code %d\n%s", code, out)
	}
}

func TestLs(t *testing.T) {
	code, out := runBrowse(t, newBrowse(), "ls", "-folder", "projects")
	mustHave(t, out, "dir\tsub\t3 B", "file\ta.txt\t11 B", "file\tQ2  report & draft.pdf\t5 B") // a path keeps its spaces
	if code != 0 {
		t.Errorf("code %d\n%s", code, out)
	}
	code, out = runBrowse(t, newBrowse(), "ls", "-folder", "projects", "-dir", "sub", "-deleted")
	mustHave(t, out, "(with deleted files)", "gone\tsub/b.txt", "dir\tsub/deep")
	if code != 0 {
		t.Errorf("deleted: code %d\n%s", code, out)
	}
	if code, out = runBrowse(t, newBrowse(), "ls"); code != 2 || !strings.Contains(out, "-folder is needed") {
		t.Errorf("no folder: code %d\n%s", code, out)
	}
}

func readFixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name + ".html")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
