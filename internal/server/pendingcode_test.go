package server

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"kaze-sync/internal/proto"
)

// The pending enrollment codes are visible on the overview and can be cancelled (design 2.5 "待注册项"). The tests
// read the pages in the base language, zh-CN.

func pendingEnv(t *testing.T) (*env, func(path string, form url.Values) (int, string), func() string) {
	t.Helper()
	e := newEnv(t)
	e.setAdminPassword("pw")
	c := e.webClient()
	e.login(c, "pw")
	return e, func(p string, f url.Values) (int, string) { return e.post(c, p, f) }, func() string { _, b := e.get(c, "/"); return b }
}

func TestPendingCodeIsListedAndCancelled(t *testing.T) {
	e, post, overview := pendingEnv(t)
	if strings.Contains(overview(), `data-pending=`) {
		t.Fatal("a pending row without a code")
	}
	if st, _ := post("/devices/add", url.Values{"name": {"phone"}}); st != 200 {
		t.Fatalf("add: %d", st)
	}
	page := overview()
	for _, want := range []string{`data-pending="phone"`, `action="/devices/pending/cancel"`, `name="name" value="phone"`, "data-countdown="} {
		if !strings.Contains(page, want) {
			t.Errorf("overview lacks %q", want)
		}
	}
	if strings.Contains(page, `class="dn" href="/devices/`) {
		t.Error("a pending entry is listed as a device (a link to a device page)")
	}
	// The count in the title is the registered devices only.
	if !strings.Contains(page, `<h2>设备</h2><span class="count">0</span>`) {
		t.Error("the device count includes the pending entry")
	}
	if st, _ := post("/devices/add", url.Values{"name": {"phone"}}); st != 409 {
		t.Errorf("same name again: %d, want 409", st)
	}
	if st, _ := post("/devices/pending/cancel", url.Values{"name": {"phone"}}); st != 303 {
		t.Fatalf("cancel: %d, want 303", st)
	}
	if strings.Contains(overview(), `data-pending=`) || len(e.s.codes) != 0 {
		t.Error("the entry is still there after the cancel")
	}
	if st, _ := post("/devices/add", url.Values{"name": {"phone"}}); st != 200 {
		t.Errorf("the name is not free after the cancel: %d", st)
	}
}

func TestPendingCodeCancelledCodeCannotEnroll(t *testing.T) {
	e, post, _ := pendingEnv(t)
	_, body := post("/devices/add", url.Values{"name": {"phone"}})
	i := strings.Index(body, `class="code-big">`) + len(`class="code-big">`)
	code := body[i : i+strings.Index(body[i:], "<")]
	post("/devices/pending/cancel", url.Values{"name": {"phone"}})
	if st, _ := e.api("", "enroll", proto.EnrollReq{Code: code, OS: "linux"}); st != 401 {
		t.Errorf("a cancelled code enrolled: %d", st)
	}
}

func TestPendingCodeDuplicateErrorSaysWhenItExpires(t *testing.T) {
	e, post, _ := pendingEnv(t)
	post("/devices/add", url.Values{"name": {"phone"}})
	e.clk.Add(4*time.Minute + 30*time.Second)
	st, body := post("/devices/add", url.Values{"name": {"phone"}})
	if st != 409 || !strings.Contains(body, "待注册") || !strings.Contains(body, "11 分钟") {
		t.Errorf("duplicate of a pending name: %d\n%s", st, body)
	}
	e.enrollDevice("laptop", "linux")
	st, body = post("/devices/add", url.Values{"name": {"laptop"}})
	if st != 409 || !strings.Contains(body, "已有同名设备") {
		t.Errorf("duplicate of a device: %d", st)
	}
}

func TestPendingCodeExpiresAndEnrollRemovesIt(t *testing.T) {
	e, post, overview := pendingEnv(t)
	post("/devices/add", url.Values{"name": {"a"}})
	post("/devices/add", url.Values{"name": {"b"}})
	e.clk.Add(codeLife + time.Second)
	if strings.Contains(overview(), `data-pending=`) {
		t.Error("an expired code is still listed")
	}
	if st, _ := post("/devices/pending/cancel", url.Values{"name": {"a"}}); st != 404 {
		t.Errorf("cancel of an expired entry: %d, want 404", st)
	}
	_, body := post("/devices/add", url.Values{"name": {"c"}})
	i := strings.Index(body, `class="code-big">`) + len(`class="code-big">`)
	code := body[i : i+strings.Index(body[i:], "<")]
	if st, _ := e.api("", "enroll", proto.EnrollReq{Code: code, OS: "linux"}); st != 200 {
		t.Fatalf("enroll: %d", st)
	}
	page := overview()
	if strings.Contains(page, `data-pending=`) || !strings.Contains(page, `class="dn" href="/devices/`) {
		t.Error("after the enrollment the entry is not a device, or still pending")
	}
}

func TestPendingCodeOrderAndBump(t *testing.T) {
	e, post, overview := pendingEnv(t)
	post("/devices/add", url.Values{"name": {"zeta"}})
	post("/devices/add", url.Values{"name": {"alpha"}})
	page := overview()
	if a, z := strings.Index(page, `data-pending="alpha"`), strings.Index(page, `data-pending="zeta"`); a < 0 || z < a {
		t.Error("the pending rows are not ordered by name")
	}
	e.s.mu.Lock()
	before := e.s.uiGen
	e.s.mu.Unlock()
	post("/devices/pending/cancel", url.Values{"name": {"zeta"}})
	e.s.mu.Lock()
	after := e.s.uiGen
	e.s.mu.Unlock()
	if after == before {
		t.Error("a cancel does not tell the open pages")
	}
}

func TestPendingCodeNeedsSession(t *testing.T) {
	e := newEnv(t)
	e.setAdminPassword("pw")
	if st, _ := e.post(e.webClient(), "/devices/pending/cancel", url.Values{"name": {"x"}}); st == 200 || st == 404 {
		t.Errorf("cancel without a session: %d", st)
	}
}

// Every state x event pair of codeTable against the real code: the table says what the handlers may do.
func TestCodeTableMatchesHandlers(t *testing.T) {
	for _, st := range []codeState{codeNone, codeWaiting} {
		for _, ev := range []codeEvent{evAdd, evCancel, evExpire, evEnroll} {
			_, ok := codeNext(st, ev)
			want := map[[2]int]bool{
				{int(codeNone), int(evAdd)}: true, {int(codeWaiting), int(evCancel)}: true,
				{int(codeWaiting), int(evExpire)}: true, {int(codeWaiting), int(evEnroll)}: true,
			}[[2]int{int(st), int(ev)}]
			if ok != want {
				t.Errorf("codeNext(%v, %v) allowed = %v, want %v", st, ev, ok, want)
			}
		}
	}
}

// A countdown that reaches zero shows "Expired" for the whole sentence, not "Expired left".
func TestCountdownScript(t *testing.T) {
	t.Parallel()
	runJSTest(t, "countdown.test.js")
}
