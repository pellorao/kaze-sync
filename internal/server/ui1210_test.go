package server

import (
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"
)

// "Keep the default" returns to the page it was clicked on (the form carries that page's address in `back`: the pages
// send no Referer). An address that is not a local path is ignored and the folder page is used, as before.
func TestWcAckReturnsToTheClickedPage(t *testing.T) {
	t.Parallel()
	l := newLockEnv(t)
	base := "/folders/" + itoa(l.f)
	for _, c := range []struct{ back, want string }{
		{"", base},
		{"/", "/"},
		{"/devices/" + itoa(l.b) + "?x=1", "/devices/" + itoa(l.b) + "?x=1"},
		{"https://evil.example/", base},
		{"//evil.example/", base},
		{`/\evil.example`, base},
		{"evil", base},
		{"/a\r\nSet-Cookie: x=1", base},
	} {
		resp, err := l.web.PostForm(l.ts.URL+base+"/wc-ack", url.Values{"back": {c.back}})
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 303 || resp.Header.Get("Location") != c.want {
			t.Errorf("back %q: %d to %q, want %q", c.back, resp.StatusCode, resp.Header.Get("Location"), c.want)
		}
	}
}

// The form of the reminder is marked so that the script fills `back`, and the script sets it from the address bar.
func TestWcAckFormAsksForBack(t *testing.T) {
	t.Parallel()
	l := newLockEnv(t)
	_, page := l.get(l.web, "/")
	if !regexp.MustCompile(`<form method="post" action="/folders/\d+/wc-ack"[^>]* data-back[ >]`).MatchString(page) {
		t.Errorf("the keep-default form is not marked data-back")
	}
}

func TestBackScript(t *testing.T) {
	t.Parallel()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	cmd := exec.Command(node, "--test", "back.test.js")
	cmd.Dir = "jstest"
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// A locked address gets the login page (in the language of the browser) with 429, not a bare English line.
func TestLockedLoginIsAStyledPage(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.setAdminPassword("secret")
	c := e.webClient()
	for i := 0; i < 10; i++ {
		e.login(c, "wrong")
	}
	for lang, want := range map[string]string{"zh-CN": "失败次数过多", "en": "Too many failed attempts", "ja": "失敗", "ko": "실패 횟수", "zh-TW": "失敗次數過多"} {
		req, _ := http.NewRequest("POST", e.ts.URL+"/login", strings.NewReader(url.Values{"password": {"secret"}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept-Language", lang)
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, body := readAll(resp)
		if resp.StatusCode != 429 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
			t.Errorf("%s: %d %q", lang, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
		if !strings.Contains(body, want) || !strings.Contains(body, `class="login"`) || strings.Contains(body, "too many failures") {
			t.Errorf("%s: the locked page does not say %q in the login page:\n%.1500s", lang, want, body)
		}
	}
}

func readAll(resp *http.Response) (int, string) {
	defer resp.Body.Close()
	var sb strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return resp.StatusCode, sb.String()
}

// A decision for a device that is offline says so in the row and in the group note, and promises no "soon"; the
// online wording stays as it was. Both keep data-waiting (the page refreshes by itself while it is there).
func TestHeldWaitingNamesOfflineDevice(t *testing.T) {
	t.Parallel()
	l, it := heldEnv(t)
	l.heldReport(l.tb, l.f, it)
	seen := l.seq(l.f)
	l.post(l.web, "/folders/"+itoa(l.f)+"/resolve", url.Values{"device": {itoa(l.b)}, "scope": {"d:D"}, "action": {"discard"}, "seen": {itoa(seen)}})
	l.pollActions(l.tb, l.f) // B polls: it is online, and the decision is on its way
	page := func() string { _, p := l.get(l.web, "/folders/"+itoa(l.f)+"?held="+itoa(l.b)); return p }
	offlineRow := trFor("zh-CN").T("dlg.held.waitingOffline", "device", "B")
	on := page()
	if !strings.Contains(on, "稍后执行") || !strings.Contains(on, "等待 B 执行") || strings.Contains(on, offlineRow) {
		t.Errorf("online wording changed:\n%.3000s", regexp.MustCompile(`(?s)id="dlg-held".*`).FindString(on))
	}
	l.clk.Add(2 * time.Minute) // past the online window, inside the time a decision is waited for
	off := page()
	if !strings.Contains(off, "data-waiting") || !strings.Contains(off, offlineRow) || strings.Contains(off, "稍后执行") {
		t.Errorf("offline wording:\n%.3000s", regexp.MustCompile(`(?s)id="dlg-held".*`).FindString(off))
	}
}
