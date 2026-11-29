package main

import (
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// rulesOpts is what -rules was asked to do: append lines to the exclusion rules of one folder (or the global ones).
type rulesOpts struct {
	On     bool
	Folder string // a folder id or name; "" with Global
	Global bool
	Add    []string
	Apply  bool
	Show   bool // print the saved rules; -add is then optional
}

// stringList is a repeatable string flag.
type stringList []string

func (s *stringList) String() string     { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error { *s = append(*s, v); return nil }

var (
	ruleBoxRe   = regexp.MustCompile(`(?s)<textarea class="code" name="rules"[^>]*>(.*?)</textarea>`)
	hitsCountRe = regexp.MustCompile(`data-hits="(\d+)"`)
	hitPathRe   = regexp.MustCompile(`<span class="p">(.*?)</span>`)
	hitsMoreRe  = regexp.MustCompile(`<div class="more-n">(.*?)</div>`)
	confirmRe   = regexp.MustCompile(`name="confirm" value="([^"]*)"`)
	folderRowRe = regexp.MustCompile(`<a href="/folders/(\d+)"[^>]*>(.*?)</a>`)
)

// normRules turns a rule text as the server stores it: LF line ends, no trailing line ends.
func normRules(s string) string {
	return strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
}

// currentRules reads the saved rule text out of a folder page or the settings page.
func currentRules(page string) (string, error) {
	m := ruleBoxRe.FindStringSubmatch(page)
	if m == nil {
		return "", errors.New("no rule box on the page (page layout changed?)")
	}
	return normRules(html.UnescapeString(m[1])), nil
}

// appendRules adds the lines that are not already in the text (compared as whole lines) and returns the new text and
// the lines that were added.
func appendRules(text string, add []string) (string, []string) {
	have := map[string]bool{}
	var lines []string
	if text != "" {
		lines = strings.Split(text, "\n")
	}
	for _, l := range lines {
		have[l] = true
	}
	var added []string
	for _, a := range add {
		a = strings.TrimRight(a, "\r\n")
		if strings.TrimSpace(a) == "" || have[a] {
			continue
		}
		have[a] = true
		lines = append(lines, a)
		added = append(added, a)
	}
	return strings.Join(lines, "\n"), added
}

func (o rulesOpts) validate() error {
	switch {
	case o.Global == (o.Folder != ""):
		return errors.New("-rules needs exactly one of -folder and -global")
	case len(o.Add) == 0 && !o.Show:
		return errors.New("-rules needs at least one -add LINE (or -show)")
	}
	return nil
}

// folderID finds a folder's numeric id: a number as given, a name through the overview page's folder list. A number
// that is also another folder's name is ambiguous and refused (-rules -apply deletes files on the server).
func folderID(overview, folder string) (string, error) {
	if isNumber(folder) {
		// a number names the id; any other folder whose name has the same numeric value ("07" for 7) is a conflict
		n, _ := strconv.ParseUint(folder, 10, 64)
		for _, r := range rowsOf(folderRowRe, overview) {
			if m, err := strconv.ParseUint(r[1], 10, 64); err == nil && m == n && r[0] != strconv.FormatUint(n, 10) {
				return "", fmt.Errorf("folder %q is ambiguous (it is the id of folder %d and the name of folder %s %q): rename one of them", folder, n, r[0], r[1])
			}
		}
	}
	id, _, err := folderRef(overview, folder)
	switch {
	case err != nil && strings.Contains(err.Error(), "ambiguous"):
		return "", err
	case err != nil && isNumber(folder):
		return folder, nil // not listed on the overview: use the number as given
	case err != nil:
		return "", fmt.Errorf("no folder named %q on the overview: give its numeric id", folder)
	}
	return id, nil
}

// preview is the server's answer to the dry run of a rule text.
type rulesPreview struct {
	Total   int
	Paths   []string
	Summary string
	Token   string
}

func parsePreview(frag string) (rulesPreview, error) {
	var p rulesPreview
	m := hitsCountRe.FindStringSubmatch(frag)
	if m == nil {
		return p, errors.New("the preview answered something unreadable")
	}
	p.Total, _ = strconv.Atoi(m[1])
	for _, h := range hitPathRe.FindAllStringSubmatch(frag, -1) {
		p.Paths = append(p.Paths, plain(h[1]))
	}
	if s := hitsMoreRe.FindStringSubmatch(frag); s != nil {
		p.Summary = plain(s[1])
	}
	if t := confirmRe.FindStringSubmatch(frag); t != nil {
		p.Token = html.UnescapeString(t[1])
	}
	return p, nil
}

func postForm(c *http.Client, u string, v url.Values) (*http.Response, []byte, error) {
	req, _ := http.NewRequest("POST", u, strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept-Language", "en")
	resp, err := c.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	return resp, b, nil
}

// runRules appends lines to the exclusion rules. It always reads the saved rules, asks the server to preview the new
// text (nothing is stored) and prints the files the save would delete from the server; only with -apply does it send
// the save, carrying the preview's token, so the server saves only if the same files are still the ones listed.
// Exit status: 0 done (or nothing to add, or only a preview), 1 the saved rules differ afterwards, 2 refused or
// unreadable.
func runRules(c *http.Client, base string, o rulesOpts, w io.Writer) int {
	say := func(f string, a ...any) { fmt.Fprintf(w, f+"\n", a...) }
	if err := o.validate(); err != nil {
		say("adminstatus: %v", err)
		return 2
	}
	page, rulesURL, label := "/settings", "/rules", "global rules"
	if !o.Global {
		ov, err := pageOf(c, base+"/")
		if err != nil {
			say("adminstatus: %v", err)
			return 2
		}
		id, err := folderID(ov, o.Folder)
		if err != nil {
			say("adminstatus: %v", err)
			return 2
		}
		page, rulesURL, label = "/folders/"+id, "/folders/"+id+"/rules", "rules of folder "+o.Folder
	}
	body, err := pageOf(c, base+page)
	if err != nil {
		say("adminstatus: %v", err)
		return 2
	}
	old, err := currentRules(body)
	if err != nil {
		say("adminstatus: %v", err)
		return 2
	}
	if o.Show {
		say("%s", old)
	}
	text, added := appendRules(old, o.Add)
	say("%s: %d line(s) saved now", label, len(strings.Split(old, "\n"))-btoi(old == ""))
	if len(added) == 0 && len(o.Add) == 0 {
		return 0
	}
	if len(added) == 0 {
		say("nothing to add: every given line is already there")
		return 0
	}
	for _, a := range added {
		say("  + %s", a)
	}
	resp, b, err := postForm(c, base+rulesURL+"/preview", url.Values{"rules": {text}})
	if err != nil {
		say("adminstatus: %v", err)
		return 2
	}
	if resp.StatusCode != 200 {
		say("adminstatus: the server refused the new rule text: status %d (a line it cannot parse, or the text is too long)", resp.StatusCode)
		return 2
	}
	pv, err := parsePreview(string(b))
	if err != nil {
		say("adminstatus: %v", err)
		return 2
	}
	say("the save would delete %d file(s) from the server (clients keep their local copies)", pv.Total)
	for _, p := range pv.Paths {
		say("    %s", p)
	}
	if pv.Summary != "" {
		say("  %s", pv.Summary)
	}
	if !o.Apply {
		say("dry run: nothing saved; add -apply to save")
		return 0
	}
	resp, _, err = postForm(c, base+rulesURL, url.Values{"rules": {text}, "confirm": {pv.Token}})
	if err != nil {
		say("adminstatus: %v", err)
		return 2
	}
	if resp.StatusCode != http.StatusSeeOther {
		why := "the files changed since the preview, nothing saved: run again"
		if resp.StatusCode != http.StatusConflict {
			why = "status " + strconv.Itoa(resp.StatusCode)
		}
		say("adminstatus: the server refused the save: %s", why)
		return 2
	}
	if loc, err := resp.Location(); err == nil && loc.Query().Get("removed") != "" {
		say("saved; the server deleted %s file(s)", loc.Query().Get("removed"))
	} else {
		say("saved")
	}
	after, err := pageOf(c, base+page)
	if err != nil {
		say("adminstatus: %v", err)
		return 2
	}
	if got, err := currentRules(after); err != nil || got != text {
		say("adminstatus: the saved rules are not the text that was sent: read them back on the page")
		return 1
	}
	say("read back: the saved rules are the new text")
	return 0
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}
