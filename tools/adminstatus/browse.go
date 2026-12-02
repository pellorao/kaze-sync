package main

import (
	"errors"
	"html"
	"net/url"
	"regexp"
	"strings"
)

// The verbs here read what the folder page shows: its version history dialog and its listing, with deleted files.
// They only read. The write verbs for notification subscriptions are in push.go.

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

type versionRow struct {
	ID, Time, Size, Device, State string // State: "current", "current, deleted" or "" for an old version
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
			r.State = "current"
		} else {
			r.State = "current, deleted"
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
		a.say("  id %s\t%s\t%s\t%s\t%s", id, r.Time, r.Size, r.Device, r.State)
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
