package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// The verbs here are the rest of what the pages offered: deleting and testing a notification subscription (the
// bell's "delete from the list"), and reading what the folder page shows (its version history dialog and its
// listing, with deleted files). push-del and push-test change state or reach a browser, so they are dry runs
// until -yes; versions and ls only read.

var (
	verTableRe = regexp.MustCompile(`(?s)<table class="vers">(.*?)</table>`)
	verRowRe   = regexp.MustCompile(`(?s)<tr>(.*?)</tr>`)
	verTimeRe  = regexp.MustCompile(`<time datetime="[^"]*">([^<]*)</time>`)
	verAskRe   = regexp.MustCompile(`data-ask="(\d+)"`)
	verCellRe  = regexp.MustCompile(`(?s)<td class="r num">(.*?)</td><td class="dev">(.*?)</td>`)
	verTagRe   = regexp.MustCompile(`<span class="tag( ok)?">`)
	lsRowRe    = regexp.MustCompile(`(?s)<tr class="[^"]*" data-kind="(\w+)" data-path="([^"]*)" data-name="[^"]*"(.*?)</tr>`)
	lsSizeRe   = regexp.MustCompile(`(?s)<td class="size">(.*?)</td>`)
	lsTimeRe   = regexp.MustCompile(`(?s)<td class="time">(.*?)</td>`)
)

// postJSON posts a JSON body to a push endpoint; these answer with JSON or 204, and 401 when the session is gone.
func (a *admin) postJSON(path string, v any) (int, []byte, error) {
	body, _ := json.Marshal(v)
	req, _ := http.NewRequest("POST", a.base+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Language", "en")
	resp, err := a.c.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, b, nil
}

// pushRefusal says why a push endpoint refused: its {"error"} code.
func pushRefusal(status int, body []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error != "" {
		if status == http.StatusUnauthorized {
			return "the session is gone (login): nothing was changed; run again"
		}
		return fmt.Sprintf("status %d: %s", status, e.Error)
	}
	return fmt.Sprintf("status %d", status)
}

type pushList struct {
	Mode string `json:"mode"`
	Subs []sub  `json:"subs"`
}

func (a *admin) subscriptions() ([]sub, error) {
	b, code, err := get(a.c, a.base+"/push/subscriptions")
	if err != nil {
		return nil, err
	}
	var p pushList
	if code != 200 || json.Unmarshal(b, &p) != nil || p.Mode == "" {
		return nil, fmt.Errorf("cannot read /push/subscriptions (status %d)", code)
	}
	return p.Subs, nil
}

// subRef finds the one subscription whose id is ref.
func (a *admin) subRef(ref string) (sub, error) {
	if ref == "" {
		return sub{}, errors.New("-sub is needed (the subscription id from the notifications list)")
	}
	subs, err := a.subscriptions()
	if err != nil {
		return sub{}, err
	}
	for _, s := range subs {
		if s.ID == ref {
			return s, nil
		}
	}
	return sub{}, fmt.Errorf("no notification subscription %q (have %d)", ref, len(subs))
}

func (s sub) String() string {
	state := "ok"
	if s.Gone {
		state = "gone"
	}
	last := "never pushed"
	if s.Last != nil {
		last = fmt.Sprintf("last push status %d", s.Last.Status)
	}
	return fmt.Sprintf("%s (%s, %s, %s)", s.ID, s.Browser, state, last)
}

// pushDel removes one row of the notification list (what the web page's delete button posts).
func (a *admin) pushDel(ref string) (int, error) {
	s, err := a.subRef(ref)
	if err != nil {
		return 0, err
	}
	a.say("would delete notification subscription %s: that browser stops getting pushes until it turns them on again", s)
	if !a.yes {
		a.dry()
		return 0, nil
	}
	status, b, err := a.postJSON("/push/unsubscribe", map[string]string{"id": s.ID})
	if err != nil {
		return 0, err
	}
	if status != http.StatusNoContent {
		a.say("adminstatus: the server refused it: %s", pushRefusal(status, b))
		return 2, nil
	}
	subs, err := a.subscriptions()
	if err != nil {
		return 0, err
	}
	for _, x := range subs {
		if x.ID == s.ID {
			a.say("adminstatus: the subscription is still on the list")
			return 1, nil
		}
	}
	a.say("deleted; read back: the subscription is gone from the list")
	return 0, nil
}

// pushTest sends one test push to a subscription. It reaches a browser and records the result as that
// subscription's last push, so it is a dry run until -yes.
func (a *admin) pushTest(ref string) (int, error) {
	s, err := a.subRef(ref)
	if err != nil {
		return 0, err
	}
	a.say("would send a test push to %s", s)
	if !a.yes {
		a.dry()
		return 0, nil
	}
	status, b, err := a.postJSON("/push/test", map[string]string{"id": s.ID})
	if err != nil {
		return 0, err
	}
	if status != http.StatusOK {
		a.say("adminstatus: the server refused it: %s", pushRefusal(status, b))
		return 2, nil
	}
	var r struct {
		Status int    `json:"status"`
		MS     int64  `json:"ms"`
		Err    string `json:"err"`
	}
	if json.Unmarshal(b, &r) != nil {
		return 0, errors.New("/push/test answered something unreadable")
	}
	a.say("test push: push service status %d in %d ms%s", r.Status, r.MS, map[bool]string{true: ", error: " + r.Err}[r.Err != ""])
	if r.Status < 200 || r.Status > 299 {
		return 1, nil
	}
	return 0, nil
}

type versionRow struct {
	ID, Time, Size, Device, Mark string // Mark: "current", "current, deleted" or "" for an old version
}

// parseVersions reads the rows of the version history dialog; the old versions carry their id in the restore button.
func parseVersions(page string) ([]versionRow, error) {
	t := verTableRe.FindStringSubmatch(page)
	if t == nil {
		return nil, errors.New("the page has no version history table (the file has no history, or the page changed)")
	}
	var rows []versionRow
	for _, m := range verRowRe.FindAllStringSubmatch(t[1], -1) {
		tm, cells := verTimeRe.FindStringSubmatch(m[1]), verCellRe.FindStringSubmatch(m[1])
		if tm == nil || cells == nil {
			continue // the header or the "no history" row
		}
		r := versionRow{Time: plain(tm[1]), Size: plain(cells[1]), Device: plain(cells[2])}
		if id := verAskRe.FindStringSubmatch(m[1]); id != nil {
			r.ID = id[1]
		} else if tag := verTagRe.FindStringSubmatch(m[1]); tag != nil && tag[1] != "" {
			r.Mark = "current"
		} else {
			r.Mark = "current, deleted"
		}
		rows = append(rows, r)
	}
	return rows, nil
}

func (a *admin) folderPage(folder string, q url.Values) (id, name, page string, err error) {
	if folder == "" {
		return "", "", "", errors.New("-folder is needed")
	}
	ov, err := a.overview()
	if err != nil {
		return "", "", "", err
	}
	if id, name, err = folderRef(ov, folder); err != nil {
		return "", "", "", err
	}
	page, err = pageOf(a.c, a.base+"/folders/"+id+"?"+q.Encode())
	return id, name, page, err
}

// versions lists a file's history: the ids that restore -version takes.
func (a *admin) versions(folder, path string) (int, error) {
	path = strings.Trim(path, "/")
	if path == "" {
		return 0, errors.New("versions needs -path of the file")
	}
	_, name, page, err := a.folderPage(folder, url.Values{"file": {path}})
	if err != nil {
		return 0, err
	}
	rows, err := parseVersions(page)
	if err != nil {
		return 0, err
	}
	a.say("versions of %s/%s (times UTC; restore an old one with: restore -folder %s -version ID)", name, path, folder)
	if len(rows) == 0 {
		a.say("  no history for this file")
	}
	for _, r := range rows {
		id := r.ID
		if id == "" {
			id = "-"
		}
		a.say("  id %s\t%s\t%s\t%s\t%s", id, r.Time, r.Size, r.Device, r.Mark)
	}
	return 0, nil
}

// ls lists a directory of a folder as the folder page shows it; with -deleted, the deleted files.
func (a *admin) ls(folder, dir string, deleted bool) (int, error) {
	dir = strings.Trim(dir, "/")
	q := url.Values{"dir": {dir}}
	if deleted {
		q.Set("deleted", "1")
	}
	_, name, page, err := a.folderPage(folder, q)
	if err != nil {
		return 0, err
	}
	n := 0
	a.say("%s/%s%s (times UTC)", name, dir, map[bool]string{true: " (with deleted files)"}[deleted])
	for _, m := range lsRowRe.FindAllStringSubmatch(page, -1) {
		size, tm := plain(firstGroup(lsSizeRe, m[3])), plain(firstGroup(lsTimeRe, m[3]))
		a.say("  %s\t%s\t%s\t%s", m[1], html.UnescapeString(m[2]), size, tm) // the path as it is: whitespace and all
		n++
	}
	if n == 0 {
		a.say("  (empty)")
	}
	return 0, nil
}
