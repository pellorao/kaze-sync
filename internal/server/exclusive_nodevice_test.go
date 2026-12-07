package server

import (
	"html"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

var errMsg = regexp.MustCompile(`<span class="err-msg">([^<]*)</span>`)

const exclusiveRadio = `<input type="radio" name="mode" value="exclusive"`

// A folder no device maps cannot be given an exclusive writer: the option is disabled in the dialog.
func TestExclusiveOptionDisabledWhenNoDeviceMapsTheFolder(t *testing.T) {
	t.Parallel()
	l := newLockEnv(t)
	empty := l.env.folder("Alpha")
	_, page := l.get(l.web, "/folders/"+itoa(empty))
	i := strings.Index(page, exclusiveRadio)
	if i < 0 || !strings.HasPrefix(page[i+len(exclusiveRadio):], " disabled") {
		t.Errorf("the exclusive option of a folder with no device is not disabled: %.120s", page[max(i, 0):])
	}
	_, page = l.get(l.web, "/folders/"+itoa(l.f))
	if i := strings.Index(page, exclusiveRadio); i < 0 || strings.HasPrefix(page[i+len(exclusiveRadio):], " disabled") {
		t.Errorf("the exclusive option of a mapped folder must stay enabled")
	}
}

// A forged or stale save with no usable device gets the hint of the dialog, never a device named by its number.
func TestExclusiveWithoutDeviceSaysWhy(t *testing.T) {
	t.Parallel()
	l := newLockEnv(t)
	empty := l.env.folder("Alpha")
	want := html.EscapeString(baseKeys(t)["dlg.lock.none"])
	for _, dev := range []string{"", "0", "999"} {
		form := url.Values{"path": {""}, "mode": {"exclusive"}}
		if dev != "" {
			form.Set("device", dev)
		}
		st, page := l.post(l.web, "/folders/"+itoa(empty)+"/writectl", form)
		if st != 400 {
			t.Fatalf("device %q: status %d", dev, st)
		}
		m := errMsg.FindStringSubmatch(page)
		if m == nil || m[1] != want {
			t.Errorf("device %q: the message under the field is %q, want %q", dev, m, want)
		}
	}
}

// When a save is refused the dialog opens again on what the user chose, not on the setting stored before.
func TestRefusedWriteControlSaveKeepsTheChoice(t *testing.T) {
	t.Parallel()
	l := newLockEnv(t)
	other := l.env.folder("Beta")
	l.env.mapFolder(l.a, other, "/beta") // B exists but does not map this folder
	st, page := l.post(l.web, "/folders/"+itoa(other)+"/writectl", url.Values{"path": {""}, "mode": {"exclusive"}, "device": {itoa(l.b)}})
	if st != 400 {
		t.Fatalf("status %d", st)
	}
	if !strings.Contains(page, `data-wc-mode="exclusive"`) || !strings.Contains(page, `data-wc-dev="`+itoa(l.b)+`"`) {
		i := strings.Index(page, `id="dlg-wc"`)
		t.Errorf("the dialog does not keep the chosen mode and device: %.400s", page[max(i, 0):])
	}
}
