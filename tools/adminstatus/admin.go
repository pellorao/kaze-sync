package main

import (
	"errors"
	"flag"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// The verbs below are the rest of the operations that only the web pages offered (devices, folders, settings, write
// control, restore). Each one is a dry run that prints what it would send; only -yes submits it. The web handlers
// answer a success with a redirect and a refusal with a page that carries the message, which refusal() reads.

var (
	errMsgRe    = regexp.MustCompile(`class="err-msg"[^>]*>([^<]+)<`)
	codeBigRe   = regexp.MustCompile(`<span class="code-big">([^<]+)</span>`)
	cmdLinuxRe  = regexp.MustCompile(`<code id="cmd-linux">([^<]*)</code>`)
	cmdWinRe    = regexp.MustCompile(`<code id="cmd-win">([^<]*)</code>`)
	keepDaysRe  = regexp.MustCompile(`name="keep_days" value="(\d+)"`)
	windowRe    = regexp.MustCompile(`name="window" value="(\d+)"`)
	tzFixedRe   = regexp.MustCompile(`name="tz_mode" value="fixed" checked`)
	tzSelectRe  = regexp.MustCompile(`(?s)<select name="tz"[^>]*><option value="([^"]*)" selected>`)
	mapRowRe    = regexp.MustCompile(`<tr data-folder="(\d+)" data-name="([^"]*)" data-path="([^"]*)"( data-adopt="1")?`)
	deviceName  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
	timeZoneRe  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+-]*(/[A-Za-z0-9_+-]+){0,2}$`)
	pvCountRe   = regexp.MustCompile(`data-count="(\d+)"`)
	pvHeadRe    = regexp.MustCompile(`(?s)<div class="preview-h"[^>]*>.*?<span>(.*?)</span>`)
	pvFirstRe   = regexp.MustCompile(`(?s)<div class="first-n">.*?<span>(.*?)</span>`)
	pvItemRe    = regexp.MustCompile(`<li><span class="p">(.*?)</span><span class="s (deleted|changed)">`)
	folderIDRe  = regexp.MustCompile(`^/folders/(\d+)`)
	deviceRowRe = regexp.MustCompile(`<a class="dn" href="/devices/(\d+)">(.*?)</a>`)
	pendingRe   = regexp.MustCompile(`<tr class="pend" data-pending="([^"]+)"`)
)

// refusal says why the server did not take a form: the message of its error page or dialog.
func refusal(status int, body []byte) string {
	if m := errMsgRe.FindSubmatch(body); m != nil {
		return fmt.Sprintf("status %d: %s", status, plain(string(m[1])))
	}
	return fmt.Sprintf("status %d", status)
}

// admin carries what every verb needs: the client, the server, the output and the -yes switch.
type admin struct {
	c    *http.Client
	base string
	w    io.Writer
	yes  bool
}

func (a *admin) say(f string, args ...any) { fmt.Fprintf(a.w, f+"\n", args...) }

// post submits a form; it returns the response (the redirect is not followed) and the body.
func (a *admin) post(path string, v url.Values) (*http.Response, []byte, error) {
	return postForm(a.c, a.base+path, v)
}

// submit posts a form that answers 303 on success. A refusal is printed and gives exit status 2.
func (a *admin) submit(path string, v url.Values) (*http.Response, int) {
	resp, b, err := a.post(path, v)
	if err != nil {
		a.say("adminstatus: %v", err)
		return nil, 2
	}
	if resp.StatusCode == http.StatusSeeOther && !accepted(resp) {
		a.say("adminstatus: the session is gone (the server sent the request to /login): nothing was changed; run again")
		return nil, 2
	}
	if !accepted(resp) {
		a.say("adminstatus: the server refused it: %s", refusal(resp.StatusCode, b))
		return nil, 2
	}
	return resp, 0
}

// ambiguousRef is the error of a reference that is one row's id and another row's name.
type ambiguousRef string

func (e ambiguousRef) Error() string { return string(e) }

// uniqueRef finds the one row (id, name) that ref names, as its id or as its name. A ref that is one row's id and
// another row's name (a folder may be named "7") is ambiguous: a mutation must not pick either, so it is refused.
func uniqueRef(kind, ref string, rows [][2]string) (id, name string, err error) {
	var hit [][2]string
	for _, r := range rows {
		if r[0] != ref && r[1] != ref {
			continue
		}
		dup := false
		for _, h := range hit {
			dup = dup || h[0] == r[0]
		}
		if !dup {
			hit = append(hit, r)
		}
	}
	switch len(hit) {
	case 0:
		return "", "", fmt.Errorf("no %s %q on the overview", kind, ref)
	case 1:
		return hit[0][0], hit[0][1], nil
	}
	return "", "", ambiguousRef(fmt.Sprintf("%s %q is ambiguous (it is the id of %s %s %q and the name of %s %s %q): rename one of them", kind, ref, kind, hit[0][0], hit[0][1], kind, hit[1][0], hit[1][1]))
}

func rowsOf(re *regexp.Regexp, overview string) [][2]string {
	var rows [][2]string
	for _, m := range re.FindAllStringSubmatch(overview, -1) {
		rows = append(rows, [2]string{m[1], plain(m[2])})
	}
	return rows
}

// listed reports whether a row has this id (byID) or this name.
func listed(rows [][2]string, v string, byID bool) bool {
	for _, r := range rows {
		if byID && r[0] == v || !byID && r[1] == v {
			return true
		}
	}
	return false
}

// deviceRef finds the numeric id of a device by name (or a number as given) on the overview page.
func deviceRef(overview, ref string) (id, name string, err error) {
	return uniqueRef("device", ref, rowsOf(deviceRowRe, overview))
}

// folderRef finds a folder's id and name: a number as given (its name from the overview when listed).
func folderRef(overview, ref string) (id, name string, err error) {
	return folderRefIn(rowsOf(folderRowRe, overview), ref)
}

// folderRefIn is folderRef on rows already parsed.
func folderRefIn(rows [][2]string, ref string) (id, name string, err error) {
	return uniqueRef("folder", ref, rows)
}

func (a *admin) overview() (string, error) { return pageOf(a.c, a.base+"/") }

// runAdmin runs one verb with its own flags. Exit status: 0 done or a dry run, 1 the read-back differs, 2 refused or
// unreadable or bad arguments.
func runAdmin(c *http.Client, base string, args []string, w io.Writer) int {
	a := &admin{c: c, base: base, w: w}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(w)
	fs.BoolVar(&a.yes, "yes", false, "submit (without it only print what would be sent)")
	var (
		name    = fs.String("name", "", "device-add, device-cancel, folder-new, folder-rename: the name")
		device  = fs.String("device", "", "device name or id")
		folder  = fs.String("folder", "", "folder name or id")
		path    = fs.String("path", "", "device-map: the device's local path; writectl, restore, versions: a path inside the folder")
		adopt   = fs.Bool("adopt", false, "device-map: adopt the files already in the path")
		unmap   = fs.Bool("unmap", false, "device-map: remove the mapping of -folder")
		keep    = fs.Int("keep-days", -1, "settings: how many days old versions are kept (1-3650)")
		tz      = fs.String("tz", "", "settings: an IANA zone name for the pages, or \"browser\" to follow each browser")
		window  = fs.Int("window", -1, "settings: the write window in minutes (0-60)")
		mode    = fs.String("mode", "", "writectl: inherit, free, single or exclusive")
		at      = fs.String("time", "", "restore: UTC time YYYY-MM-DD HH:MM[:SS]: bring back what -path held then")
		version = fs.Int64("version", 0, "restore: bring back this old version of a file (its id)")
		last    = fs.Bool("last", false, "restore: bring back the last content of the deleted file -path")
		sub     = fs.String("sub", "", "push-del, push-test: the notification subscription id")
		dir     = fs.String("dir", "", "ls: the directory inside the folder (default: the top)")
		deleted = fs.Bool("deleted", false, "ls: include the deleted files")
		filter  = fs.String("filter", "", "restore -time: only preview paths matching this glob")
	)
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		a.say("adminstatus: unexpected argument %q", fs.Arg(0))
		return 2
	}
	// The one list of verbs: the dispatch below and the usage message come from it.
	verbs := []struct {
		name string
		run  func() (int, error)
	}{
		{"device-add", func() (int, error) { return a.deviceAdd(*name) }},
		{"device-revoke", func() (int, error) { return a.deviceRevoke(*device) }},
		{"device-cancel", func() (int, error) { return a.deviceCancel(*name) }},
		{"device-map", func() (int, error) { return a.deviceMap(*device, *folder, *path, *adopt, *unmap) }},
		{"folder-new", func() (int, error) { return a.folderNew(*name) }},
		{"folder-rename", func() (int, error) { return a.folderRename(*folder, *name) }},
		{"folder-delete", func() (int, error) { return a.folderDelete(*folder) }},
		{"settings", func() (int, error) { return a.settings(*keep, *tz, *window) }},
		{"writectl", func() (int, error) { return a.writectl(*folder, *path, *mode, *device) }},
		{"wc-ack", func() (int, error) { return a.wcAck(*folder) }},
		{"restore", func() (int, error) { return a.restore(*folder, *path, *at, *version, *last, *filter) }},
		{"push-del", func() (int, error) { return a.pushDel(*sub) }},
		{"push-test", func() (int, error) { return a.pushTest(*sub) }},
		{"versions", func() (int, error) { return a.versions(*folder, *path) }},
		{"ls", func() (int, error) { return a.ls(*folder, *dir, *deleted) }},
	}
	var names []string
	for _, v := range verbs {
		names = append(names, v.name)
	}
	var code int
	var err error
	known := false
	for _, v := range verbs {
		if v.name == args[0] {
			known = true
			code, err = v.run()
		}
	}
	if !known {
		err = fmt.Errorf("unknown verb %q (verbs: %s)", args[0], strings.Join(names, ", "))
	}
	if err != nil {
		a.say("adminstatus: %v", err)
		return 2
	}
	return code
}

func (a *admin) dry() { a.say("dry run: nothing sent; add -yes to submit") }

func (a *admin) deviceAdd(name string) (int, error) {
	name = strings.TrimSpace(name)
	if !deviceName.MatchString(name) || strings.EqualFold(name, "web") {
		return 0, errors.New("device-add needs -name of 1-32 letters, digits, - or _ (not \"web\")")
	}
	a.say("would add device %q: the server answers with a one-time enrollment code (valid 15 minutes)", name)
	if !a.yes {
		a.dry()
		return 0, nil
	}
	resp, b, err := a.post("/devices/add", url.Values{"name": {name}})
	if err != nil {
		return 0, err
	}
	m := codeBigRe.FindSubmatch(b)
	if resp.StatusCode != 200 || m == nil {
		return 0, fmt.Errorf("the server refused it: %s", refusal(resp.StatusCode, b))
	}
	a.say("enrollment code for %s (valid 15 minutes, secret: pass it only to that device): %s", name, plain(string(m[1])))
	for _, re := range []*regexp.Regexp{cmdLinuxRe, cmdWinRe} {
		if c := re.FindSubmatch(b); c != nil {
			a.say("  %s", plain(string(c[1])))
		}
	}
	return 0, nil
}

// deviceCancel withdraws the unused enrollment code of a device name: the overview lists it as a pending row and
// device-revoke does not know it (it is not a device yet).
func (a *admin) deviceCancel(name string) (int, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, errors.New("-name is needed (the name of a pending enrollment on the overview)")
	}
	pending := func() (bool, error) {
		ov, err := a.overview()
		if err != nil {
			return false, err
		}
		for _, m := range pendingRe.FindAllStringSubmatch(ov, -1) {
			if html.UnescapeString(m[1]) == name {
				return true, nil
			}
		}
		return false, nil
	}
	if ok, err := pending(); err != nil {
		return 0, err
	} else if !ok {
		return 0, fmt.Errorf("no pending enrollment %q on the overview (a registered device is removed with device-revoke)", name)
	}
	a.say("would cancel the pending enrollment of %q: its code and download links stop working at once; the name is free again", name)
	if !a.yes {
		a.dry()
		return 0, nil
	}
	if _, code := a.submit("/devices/pending/cancel", url.Values{"name": {name}}); code != 0 {
		return code, nil
	}
	if ok, err := pending(); err != nil {
		return 0, err
	} else if ok {
		a.say("adminstatus: the pending enrollment is still on the overview")
		return 1, nil
	}
	a.say("cancelled; read back: the pending enrollment is gone from the overview")
	return 0, nil
}

// mappings lists the folder mappings of a device page: folder id, name, path, adopt.
func mappings(page string) [][4]string {
	var out [][4]string
	for _, m := range mapRowRe.FindAllStringSubmatch(page, -1) {
		out = append(out, [4]string{m[1], html.UnescapeString(m[2]), html.UnescapeString(m[3]), strconv.FormatBool(m[4] != "")})
	}
	return out
}

// deviceRow resolves a device on the overview (which it returns, for a caller that needs it too) and reads its page.
func (a *admin) deviceRow(ref string) (id, name, page, ov string, err error) {
	if ref == "" {
		return "", "", "", "", errors.New("-device is needed")
	}
	ov, err = a.overview()
	if err != nil {
		return "", "", "", "", err
	}
	if id, name, err = deviceRef(ov, ref); err != nil {
		return "", "", "", "", err
	}
	page, err = pageOf(a.c, a.base+"/devices/"+id)
	return id, name, page, ov, err
}

func (a *admin) deviceRevoke(ref string) (int, error) {
	id, name, page, _, err := a.deviceRow(ref)
	if err != nil {
		return 0, err
	}
	a.say("would revoke device %s (id %s): its credentials stop working and its %d mapping(s) are removed", name, id, len(mappings(page)))
	if !a.yes {
		a.dry()
		return 0, nil
	}
	if _, code := a.submit("/devices/"+id+"/revoke", url.Values{}); code != 0 {
		return code, nil
	}
	ov, err := a.overview()
	if err != nil {
		return 0, err
	}
	if listed(rowsOf(deviceRowRe, ov), id, true) {
		a.say("adminstatus: the device is still on the overview")
		return 1, nil
	}
	a.say("revoked; read back: the device is gone from the overview")
	return 0, nil
}

func (a *admin) deviceMap(dev, folder, path string, adopt, unmap bool) (int, error) {
	id, name, page, ov, err := a.deviceRow(dev)
	if err != nil {
		return 0, err
	}
	fid, fname, err := folderRef(ov, folder)
	if err != nil {
		return 0, err
	}
	switch {
	case unmap && (path != "" || adopt):
		return 0, errors.New("-unmap takes no -path or -adopt")
	case !unmap && path == "":
		return 0, errors.New("device-map needs -path (or -unmap)")
	}
	for _, m := range mappings(page) {
		if m[0] == fid {
			a.say("now: %s maps %s at %s (adopt %s)", name, fname, m[2], m[3])
		}
	}
	form := url.Values{"folder": {fid}, "action": {"save"}, "path": {path}}
	if adopt {
		form.Set("adopt", "1")
	}
	if unmap {
		form = url.Values{"folder": {fid}, "action": {"delete"}}
		a.say("would remove the mapping of %s on %s (the device stops syncing it; its files stay on the device)", fname, name)
	} else {
		a.say("would map %s on %s at %s (adopt %v)", fname, name, path, adopt)
	}
	if !a.yes {
		a.dry()
		return 0, nil
	}
	if _, code := a.submit("/devices/"+id+"/mapping", form); code != 0 {
		return code, nil
	}
	after, err := pageOf(a.c, a.base+"/devices/"+id)
	if err != nil {
		return 0, err
	}
	var got *[4]string
	for _, m := range mappings(after) {
		if m[0] == fid {
			m := m
			got = &m
		}
	}
	switch {
	case unmap && got == nil:
		a.say("saved; read back: %s no longer maps %s", name, fname)
	case !unmap && got != nil && got[3] == strconv.FormatBool(adopt):
		a.say("saved; read back: %s maps %s at %s", name, fname, got[2])
	default:
		a.say("adminstatus: the saved mapping is not what was sent: read it back on the device page")
		return 1, nil
	}
	return 0, nil
}

func (a *admin) folderNew(name string) (int, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 64 || strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 }) {
		return 0, errors.New("folder-new needs -name of 1-64 characters without control characters")
	}
	ov, err := a.overview()
	if err != nil {
		return 0, err
	}
	rows := rowsOf(folderRowRe, ov)
	if listed(rows, name, false) || listed(rows, name, true) { // a name equal to an id would make references ambiguous
		return 0, fmt.Errorf("a folder named %q already exists", name)
	}
	a.say("would create folder %q (default write control: single; map it on a device to start syncing)", name)
	if !a.yes {
		a.dry()
		return 0, nil
	}
	resp, code := a.submit("/folders/new", url.Values{"name": {name}})
	if code != 0 {
		return code, nil
	}
	if loc, err := resp.Location(); err == nil {
		if m := folderIDRe.FindStringSubmatch(loc.Path); m != nil {
			a.say("created folder %s (id %s)", name, m[1])
			return 0, nil
		}
	}
	a.say("created folder %s", name)
	return 0, nil
}

func (a *admin) folderRename(folder, name string) (int, error) {
	name = strings.TrimSpace(name)
	if folder == "" {
		return 0, errors.New("-folder is needed")
	}
	if name == "" || len(name) > 64 || strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 }) {
		return 0, errors.New("folder-rename needs -name of 1-64 characters without control characters")
	}
	ov, err := a.overview()
	if err != nil {
		return 0, err
	}
	rows := rowsOf(folderRowRe, ov)
	id, old, err := folderRefIn(rows, folder)
	if err != nil {
		return 0, err
	}
	if name == old {
		a.say("folder %s (id %s) already has that name; nothing to do", old, id)
		return 0, nil
	}
	for _, r := range rows { // another folder's name, or another folder's id (a reference would become ambiguous)
		if r[0] != id && (r[1] == name || r[0] == name) {
			return 0, fmt.Errorf("a folder named %q already exists or has that id", name)
		}
	}
	a.say("would rename folder %s (id %s) to %q; its files, history and device mappings stay", old, id, name)
	if !a.yes {
		a.dry()
		return 0, nil
	}
	if _, code := a.submit("/folders/"+id+"/rename", url.Values{"name": {name}}); code != 0 {
		return code, nil
	}
	if ov, err = a.overview(); err != nil {
		return 0, err
	}
	for _, r := range rowsOf(folderRowRe, ov) {
		if r[0] == id && r[1] == name {
			a.say("renamed; read back: folder %s (id %s) is now %q", old, id, name)
			return 0, nil
		}
	}
	a.say("adminstatus: the overview does not show the new name")
	return 1, nil
}

func (a *admin) folderDelete(folder string) (int, error) {
	if folder == "" {
		return 0, errors.New("-folder is needed")
	}
	ov, err := a.overview()
	if err != nil {
		return 0, err
	}
	id, name, err := folderRef(ov, folder)
	if err != nil {
		return 0, err
	}
	a.say("would delete folder %s (id %s) with its whole history; the server refuses while a device still maps it", name, id)
	if !a.yes {
		a.dry()
		return 0, nil
	}
	if _, code := a.submit("/folders/"+id+"/delete", url.Values{}); code != 0 {
		return code, nil
	}
	if ov, err = a.overview(); err != nil {
		return 0, err
	}
	if listed(rowsOf(folderRowRe, ov), id, true) {
		a.say("adminstatus: the folder is still on the overview")
		return 1, nil
	}
	a.say("deleted; read back: the folder is gone from the overview")
	return 0, nil
}

// serverSettings is what the settings page shows.
type serverSettings struct {
	KeepDays, Window int // days, minutes
	TZ               string
}

func parseSettings(page string) (serverSettings, error) {
	var s serverSettings
	k, w := keepDaysRe.FindStringSubmatch(page), windowRe.FindStringSubmatch(page)
	if k == nil || w == nil {
		return s, errors.New("settings page: keep days or window not found (page layout changed?)")
	}
	s.KeepDays, _ = strconv.Atoi(k[1])
	s.Window, _ = strconv.Atoi(w[1])
	if tzFixedRe.MatchString(page) {
		if m := tzSelectRe.FindStringSubmatch(page); m != nil {
			s.TZ = html.UnescapeString(m[1])
		}
	}
	return s, nil
}

func (s serverSettings) String() string {
	tz := s.TZ
	if tz == "" {
		tz = "browser"
	}
	return fmt.Sprintf("keep %d days, time zone %s, write window %d min", s.KeepDays, tz, s.Window)
}

// settings prints the settings and, for each value given, what would change; -yes saves the changes.
func (a *admin) settings(keep int, tz string, window int) (int, error) {
	cur, err := a.readSettings()
	if err != nil {
		return 0, err
	}
	a.say("now: %s", cur)
	want := cur
	if keep != -1 {
		if keep < 1 || keep > 3650 {
			return 0, errors.New("-keep-days must be 1-3650")
		}
		want.KeepDays = keep
	}
	if tz != "" {
		if tz == "browser" {
			want.TZ = ""
		} else if len(tz) > 64 || !timeZoneRe.MatchString(tz) {
			return 0, errors.New("-tz must be an IANA zone name such as Asia/Tokyo, or browser")
		} else {
			want.TZ = tz
		}
	}
	if window != -1 {
		if window < 0 || window > 60 {
			return 0, errors.New("-window must be 0-60 minutes")
		}
		want.Window = window
	}
	if want == cur {
		a.say("nothing to change")
		return 0, nil
	}
	a.say("would save: %s", want)
	if want.KeepDays < cur.KeepDays {
		a.say("  warning: versions older than %d days are deleted at once", want.KeepDays)
	}
	if !a.yes {
		a.dry()
		return 0, nil
	}
	steps := []struct {
		on   bool
		path string
		form url.Values
	}{
		{want.KeepDays != cur.KeepDays, "/settings", url.Values{"keep_days": {strconv.Itoa(want.KeepDays)}}},
		{want.TZ != cur.TZ, "/settings/timezone", tzForm(want.TZ)},
		{want.Window != cur.Window, "/settings/window", url.Values{"window": {strconv.Itoa(want.Window)}}},
	}
	for _, st := range steps {
		if st.on {
			if _, code := a.submit(st.path, st.form); code != 0 {
				return code, nil
			}
		}
	}
	got, err := a.readSettings()
	if err != nil {
		return 0, err
	}
	if got != want {
		a.say("adminstatus: the saved settings differ: %s", got)
		return 1, nil
	}
	a.say("saved; read back: %s", got)
	return 0, nil
}

func tzForm(tz string) url.Values {
	if tz == "" {
		return url.Values{"tz_mode": {"browser"}}
	}
	return url.Values{"tz_mode": {"fixed"}, "tz": {tz}}
}

func (a *admin) readSettings() (serverSettings, error) {
	page, err := pageOf(a.c, a.base+"/settings")
	if err != nil {
		return serverSettings{}, err
	}
	return parseSettings(page)
}

func (a *admin) writectl(folder, path, mode, dev string) (int, error) {
	if folder == "" {
		return 0, errors.New("-folder is needed")
	}
	switch mode {
	case "inherit", "free", "single", "exclusive":
	default:
		return 0, errors.New("-mode must be inherit, free, single or exclusive")
	}
	path = strings.Trim(path, "/")
	switch {
	case path == "" && mode == "inherit":
		return 0, errors.New("the folder root cannot inherit: give -path, or another -mode")
	case mode == "exclusive" && dev == "":
		return 0, errors.New("-mode exclusive needs -device: the one device allowed to write")
	case mode != "exclusive" && dev != "":
		return 0, errors.New("-device goes with -mode exclusive only")
	}
	ov, err := a.overview()
	if err != nil {
		return 0, err
	}
	fid, fname, err := folderRef(ov, folder)
	if err != nil {
		return 0, err
	}
	form := url.Values{"path": {path}, "mode": {mode}}
	where, who := fname, ""
	if path != "" {
		where += "/" + path
	}
	if dev != "" {
		id, dname, err := deviceRef(ov, dev)
		if err != nil {
			return 0, err
		}
		form.Set("device", id)
		who = " for device " + dname
	}
	a.say("would set write control of %s to %s%s (this also confirms the folder's write rules)", where, mode, who)
	if !a.yes {
		a.dry()
		return 0, nil
	}
	if _, code := a.submit("/folders/"+fid+"/writectl", form); code != 0 {
		return code, nil
	}
	a.say("saved")
	return 0, nil
}

func (a *admin) wcAck(folder string) (int, error) {
	if folder == "" {
		return 0, errors.New("-folder is needed")
	}
	ov, err := a.overview()
	if err != nil {
		return 0, err
	}
	id, name, err := folderRef(ov, folder)
	if err != nil {
		return 0, err
	}
	a.say("would confirm the default write rule of folder %s (keep it as it is)", name)
	if !a.yes {
		a.dry()
		return 0, nil
	}
	if _, code := a.submit("/folders/"+id+"/wc-ack", url.Values{}); code != 0 {
		return code, nil
	}
	a.say("confirmed")
	return 0, nil
}

// restorePreview is the server's answer to "what would restore bring back".
type restorePreview struct {
	Count int
	Head  string
	First string
	Items []string // "path (changed|deleted)"
	More  string
}

func parseRestorePreview(frag string) (restorePreview, error) {
	var p restorePreview
	m := pvCountRe.FindStringSubmatch(frag)
	if m == nil {
		return p, errors.New("the preview answered something unreadable")
	}
	p.Count, _ = strconv.Atoi(m[1])
	if h := pvHeadRe.FindStringSubmatch(frag); h != nil {
		p.Head = plain(h[1])
	}
	if f := pvFirstRe.FindStringSubmatch(frag); f != nil {
		p.First = plain(f[1])
	}
	for _, it := range pvItemRe.FindAllStringSubmatch(frag, -1) {
		p.Items = append(p.Items, plain(it[1])+" ("+it[2]+")")
	}
	if s := hitsMoreRe.FindStringSubmatch(frag); s != nil {
		p.More = plain(s[1])
	}
	return p, nil
}

// restore brings back a point in time (-time, with the server's preview first), one old version (-version) or the last
// content of a deleted file (-last).
func (a *admin) restore(folder, path, at string, version int64, last bool, filter string) (int, error) {
	n := btoi(at != "") + btoi(version != 0) + btoi(last)
	switch {
	case folder == "":
		return 0, errors.New("-folder is needed")
	case n != 1:
		return 0, errors.New("restore needs exactly one of -time, -version and -last")
	case (version != 0 || last) && filter != "":
		return 0, errors.New("-filter goes with -time only")
	case last && strings.Trim(path, "/") == "":
		return 0, errors.New("-last needs -path of the deleted file")
	}
	ov, err := a.overview()
	if err != nil {
		return 0, err
	}
	id, name, err := folderRef(ov, folder)
	if err != nil {
		return 0, err
	}
	path = strings.Trim(path, "/")
	if at == "" {
		what, form := fmt.Sprintf("version %d of a file", version), url.Values{"version": {strconv.FormatInt(version, 10)}}
		if last {
			what, form = "the last content of "+path, url.Values{"path": {path}}
		}
		a.say("would bring back %s in folder %s as its new current state (no server preview for this form)", what, name)
		if !a.yes {
			a.dry()
			return 0, nil
		}
		resp, code := a.submit("/folders/"+id+"/restore", form)
		if code != 0 {
			return code, nil
		}
		if loc, err := resp.Location(); err == nil && loc.Query().Get("file") != "" {
			a.say("restored %s", loc.Query().Get("file"))
		} else {
			a.say("restored")
		}
		return 0, nil
	}
	q := url.Values{"path": {path}, "time": {at}, "filter": {filter}}
	b, status, err := get(a.c, a.base+"/folders/"+id+"/restore-preview?"+q.Encode())
	if err != nil {
		return 0, err
	}
	if status != 200 {
		return 0, fmt.Errorf("the server refused the preview: %s", refusal(status, b))
	}
	pv, err := parseRestorePreview(string(b))
	if err != nil {
		return 0, err
	}
	scope := name
	if path != "" {
		scope += "/" + path
	}
	a.say("restoring %s to its state at %s UTC would change %d file(s)", scope, at, pv.Count)
	if pv.Head != "" {
		a.say("  %s", pv.Head)
	}
	if pv.First != "" {
		a.say("  %s", pv.First)
	}
	for _, it := range pv.Items {
		a.say("    %s", it)
	}
	if pv.More != "" {
		a.say("  %s", pv.More)
	}
	if !a.yes {
		a.dry()
		return 0, nil
	}
	if pv.Count == 0 {
		a.say("nothing to restore")
		return 0, nil
	}
	resp, code := a.submit("/folders/"+id+"/restore-dir", url.Values{"path": {path}, "time": {at}})
	if code != 0 {
		return code, nil
	}
	if loc, err := resp.Location(); err == nil {
		a.say("restored %s file(s), %s failed", loc.Query().Get("restored"), loc.Query().Get("failed"))
		if n := loc.Query().Get("skipped"); n != "" {
			a.say("skipped %s file(s) that the exclusion rules cover (change the rules first to restore them):", n)
			for _, sp := range loc.Query()["sk"] {
				a.say("    %s", sp)
			}
		}
		if loc.Query().Get("failed") != "0" {
			return 1, nil
		}
	}
	return 0, nil
}
