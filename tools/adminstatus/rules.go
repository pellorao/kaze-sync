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

// rulesOpts is what -rules was asked to do: remove lines from and append lines to the exclusion rules of one folder
// (or the global ones).
type rulesOpts struct {
	On     bool
	Folder string // a folder id or name; "" with Global
	Global bool
	Add    []string
	Remove []string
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
	resyncRe    = regexp.MustCompile(`data-resync="(\d+)"`)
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

// removeRules drops every line that equals one of rm (as a whole line) and returns the new text, the lines that were
// dropped and the ones that were not in the text.
func removeRules(text string, rm []string) (string, []string, []string) {
	var lines []string
	if text != "" {
		lines = strings.Split(text, "\n")
	}
	var gone, missing []string
	for _, r := range rm {
		r = strings.TrimRight(r, "\r\n")
		if strings.TrimSpace(r) == "" {
			continue
		}
		var kept []string
		for _, l := range lines {
			if l != r {
				kept = append(kept, l)
			}
		}
		if len(kept) == len(lines) {
			missing = append(missing, r)
		} else {
			gone = append(gone, r)
		}
		lines = kept
	}
	return strings.Join(lines, "\n"), gone, missing
}

func (o rulesOpts) validate() error {
	for _, r := range o.Remove {
		for _, a := range o.Add {
			if strings.TrimRight(r, "\r\n") == strings.TrimRight(a, "\r\n") {
				return fmt.Errorf("the line %q is given to both -add and -remove", r)
			}
		}
	}
	switch {
	case o.Global == (o.Folder != ""):
		return errors.New("-rules needs exactly one of -folder and -global")
	case len(o.Add) == 0 && len(o.Remove) == 0 && !o.Show:
		return errors.New("-rules needs at least one -add LINE or -remove LINE (or -show)")
	}
	return nil
}

// folderID finds a folder's numeric id: a number as given, a name through the overview page's folder list. A number
// that is also another folder's name is ambiguous and refused (-rules -apply deletes files on the server).
func folderID(overview, folder string) (string, error) {
	return folderIDIn(rowsOf(folderRowRe, overview), folder)
}

// refuse prints an error as the tool's refusal and gives the exit status 2.
func refuse(w io.Writer, err error) int {
	fmt.Fprintln(w, "adminstatus:", err)
	return 2
}

// folderIDIn is folderID over (id, name) pairs from any page.
func folderIDIn(rows [][2]string, folder string) (string, error) {
	if isNumber(folder) {
		// a number names the id; any other folder whose name has the same numeric value ("07" for 7) is a conflict
		n, _ := strconv.ParseUint(folder, 10, 64)
		for _, r := range rows {
			if m, err := strconv.ParseUint(r[1], 10, 64); err == nil && m == n && r[0] != strconv.FormatUint(n, 10) {
				return "", fmt.Errorf("folder %q is ambiguous (it is the id of folder %d and the name of folder %s %q): rename one of them", folder, n, r[0], r[1])
			}
		}
	}
	id, _, err := folderRefIn(rows, folder)
	switch {
	case errors.As(err, new(ambiguousRef)):
		return "", err
	case err != nil && isNumber(folder):
		return folder, nil // not listed on the overview: use the number as given
	case err != nil:
		return "", fmt.Errorf("no folder named %q on the page: give its numeric id", folder)
	}
	return id, nil
}

// preview is the server's answer to the dry run of a rule text.
type rulesPreview struct {
	Total   int
	Resync  int // files that sync again under the new rules; -1: the server did not say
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
	p.Resync = -1
	if r := resyncRe.FindStringSubmatch(frag); r != nil {
		p.Resync, _ = strconv.Atoi(r[1])
	}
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

// runRules removes and appends lines of the exclusion rules. It always reads the saved rules, asks the server to preview the new
// text (nothing is stored) and prints the files the save would delete from the server; only with -apply does it send
// the save, carrying the preview's token, so the server saves only if the same files are still the ones listed. Rules
// taken away delete nothing; the preview says how many files they let sync again.
// Exit status: 0 done (or nothing to change, or only a preview), 1 the saved rules differ afterwards, 2 refused or
// unreadable.
func runRules(c *http.Client, base string, o rulesOpts, w io.Writer) int {
	say := func(f string, a ...any) { fmt.Fprintf(w, f+"\n", a...) }
	if err := o.validate(); err != nil {
		return refuse(w, err)
	}
	page, rulesURL, label := "/settings", "/rules", "global rules"
	if !o.Global {
		ov, err := pageOf(c, base+"/")
		if err != nil {
			return refuse(w, err)
		}
		id, err := folderID(ov, o.Folder)
		if err != nil {
			return refuse(w, err)
		}
		page, rulesURL, label = "/folders/"+id, "/folders/"+id+"/rules", "rules of folder "+o.Folder
	}
	body, err := pageOf(c, base+page)
	if err != nil {
		return refuse(w, err)
	}
	old, err := currentRules(body)
	if err != nil {
		return refuse(w, err)
	}
	if o.Show {
		say("%s", old)
	}
	text, removed, missing := removeRules(old, o.Remove)
	text, added := appendRules(text, o.Add)
	say("%s: %d line(s) saved now", label, len(strings.Split(old, "\n"))-btoi(old == ""))
	if len(added) == 0 && len(o.Add) == 0 && len(o.Remove) == 0 {
		return 0
	}
	for _, m := range missing {
		say("not in the rules: %s", m)
	}
	if len(added) == 0 && len(removed) == 0 {
		say("nothing to change: every line to add is already there, no line to remove is")
		return 0
	}
	for _, r := range removed {
		say("  - %s", r)
	}
	for _, a := range added {
		say("  + %s", a)
	}
	resp, b, err := postForm(c, base+rulesURL+"/preview", url.Values{"rules": {text}})
	if err != nil {
		return refuse(w, err)
	}
	if resp.StatusCode != 200 {
		say("adminstatus: the server refused the new rule text: status %d (a line it cannot parse, or the text is too long)", resp.StatusCode)
		return 2
	}
	pv, err := parsePreview(string(b))
	if err != nil {
		return refuse(w, err)
	}
	say("the save would delete %d file(s) from the server (clients keep their local copies)", pv.Total)
	for _, p := range pv.Paths {
		say("    %s", p)
	}
	if pv.Summary != "" {
		say("  %s", pv.Summary)
	}
	switch {
	case len(removed) == 0:
	case pv.Resync < 0:
		say("the server did not say how many files sync again: check before saving")
	default:
		say("files that sync again: %d file(s) the exclusion had deleted from the server and no rule covers now (the devices that kept them upload them; files never uploaded are not counted)", pv.Resync)
	}
	if !o.Apply {
		say("dry run: nothing saved; add -apply to save")
		return 0
	}
	resp, _, err = postForm(c, base+rulesURL, url.Values{"rules": {text}, "confirm": {pv.Token}})
	if err != nil {
		return refuse(w, err)
	}
	if !accepted(resp) {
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
		return refuse(w, err)
	}
	if got, err := currentRules(after); err != nil || got != normRules(text) {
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
