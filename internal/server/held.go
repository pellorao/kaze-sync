package server

// The changes devices hold for the user's decision, and the decisions (design 2.8.7, 2.8.10, 2.8.11). Both live in
// memory: a device sends its list again when the server restarts (PollResp.Boot), and a decision lost with the restart
// is made again.

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"kaze-sync/internal/proto"
	pp "kaze-sync/internal/proto/path"
)

// maxHeldItems bounds the list of held changes the server keeps per folder and device (design 2.8.10).
const maxHeldItems = proto.MaxHeldItems

// maxHeldRows is how many rows of one scope the decision dialog draws.
const maxHeldRows = 2000

// waitingFor is how long a decision counts as waiting for its device before the row shows as undecided again.
const waitingFor = 10 * time.Minute

// pendingAction is a decision that has not been seen to take effect: the device has it (delivered) or will get it
// with its next poll.
type pendingAction struct {
	proto.Action
	delivered bool
	at        time.Time
}

type actionKey struct {
	folder int64
	path   string
}

// heldHandler stores the list of held changes a device reports for a folder. The decisions the device has carried out
// are over: it reports after executing them, so the ones delivered before are cleared, and so are those for paths that
// are no longer held.
func (s *Server) heldHandler(w http.ResponseWriter, r *http.Request, d device) {
	var req proto.HeldReq
	if !readJSON(w, r, &req) {
		return
	}
	if !s.mapped(d.id, req.Folder) {
		http.Error(w, "folder not mapped to this device", http.StatusForbidden)
		return
	}
	cut := max(req.Cut, 0) // what the device itself left out
	if len(req.Items) > maxHeldItems {
		cut += len(req.Items) - maxHeldItems
		req.Items = req.Items[:maxHeldItems]
	}
	s.mu.Lock()
	rep := s.reportLocked(d.id)
	if rep.held == nil {
		rep.held = map[int64][]proto.HeldItem{}
	}
	rep.held[req.Folder] = req.Items
	if rep.heldCut == nil {
		rep.heldCut = map[int64]int{}
	}
	if cut > 0 {
		rep.heldCut[req.Folder] = cut
	} else {
		delete(rep.heldCut, req.Folder)
	}
	still := map[string]bool{}
	for _, it := range req.Items {
		still[it.Path] = true
	}
	for k, a := range rep.actions {
		if k.folder == req.Folder && (a.delivered || !still[k.path]) {
			delete(rep.actions, k)
		}
	}
	s.bumpLocked()
	s.mu.Unlock()
	writeJSON(w, map[string]int{"held": len(req.Items), "cut": cut})
}

// reportLocked returns the report of a device, made when there is none; the caller holds s.mu.
func (s *Server) reportLocked(id int64) *report {
	rep := s.reports[id]
	if rep == nil {
		rep = &report{}
		s.reports[id] = rep
	}
	return rep
}

// undelivered reports whether decisions wait for the device's next poll answer.
func (s *Server) undelivered(id int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rep := s.reports[id]; rep != nil {
		for _, a := range rep.actions {
			if !a.delivered {
				return true
			}
		}
	}
	return false
}

// deliver hands the device its decisions once.
func (s *Server) deliver(id int64) []proto.Action {
	s.mu.Lock()
	defer s.mu.Unlock()
	rep := s.reports[id]
	if rep == nil {
		return nil
	}
	var out []proto.Action
	for _, a := range rep.actions {
		if !a.delivered {
			a.delivered = true
			rep.actions[actionKey{a.Folder, a.Path}] = a
			out = append(out, a.Action)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// sortHeld puts a private slice of held changes in path order.
func sortHeld(items []proto.HeldItem) {
	sort.SliceStable(items, func(i, j int) bool { return items[i].Path < items[j].Path })
}

// heldSnap is the digest of what one scope holds: every change's path, kind, reason, base version, size and mtime,
// in path order (the caller sorts, see sortHeld). The dialog carries it (field snap), so a decision on a whole scope or a folded directory applies
// only to what the dialog showed; counts alone miss a file inside a folded row that was edited and reported again.
func heldSnap(items []proto.HeldItem) string {
	h := sha256.New()
	for _, it := range items {
		h.Write([]byte(strings.Join([]string{it.Path, it.Kind, it.Reason, strconv.FormatInt(it.BaseSeq, 10), strconv.FormatInt(it.Size, 10), strconv.FormatInt(it.MtimeNs, 10), ""}, "\x00")))
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// serverSeq is the seq of the server's entry of a path, 0 when it has none.
func (s *Server) serverSeq(folder int64, p string) int64 {
	db, err := s.folderDB(folder)
	if err != nil {
		return 0
	}
	var seq int64
	db.QueryRow(`SELECT seq FROM files WHERE path=?`, p).Scan(&seq)
	return seq
}

// resolveHandler takes the user's decisions (POST /folders/{id}/resolve). The rows of the dialog come as parallel
// fields r (expect, size, mtime and path, tab-separated) and a (the action, "" for none); a button with scope and
// action decides on every held change of that scope that the server has not changed since the dialog was drawn
// (field seen is the folder's latest seq then); a folded directory row comes as parallel fields dr (the directory)
// and da (overwrite or discard) and does the same for the changes under that directory.
func (s *Server) resolveHandler(w http.ResponseWriter, r *http.Request) error {
	f, err := s.loadFolder(r)
	if err != nil {
		return err
	}
	devID, _ := strconv.ParseInt(r.FormValue("device"), 10, 64)
	if !s.mapped(devID, f.ID) {
		return bad(http.StatusBadRequest, "/folders/"+strconv.FormatInt(f.ID, 10), "err.noDevice")
	}
	save := r.FormValue("save") != ""
	var acts []proto.Action
	valid := func(a string) bool { return a == proto.ActUpload || a == proto.ActOverwrite || a == proto.ActDiscard }
	scope := r.FormValue("scope")
	seen, _ := strconv.ParseInt(r.FormValue("seen"), 10, 64)
	wholeAct := r.FormValue("action")
	// a folded directory row (design 2.8.11) takes the whole-scope actions for what is under it
	dirAct := map[string]string{}
	dirs, das := r.PostForm["dr"], r.PostForm["da"]
	for i := 0; i < len(dirs) && i < len(das); i++ {
		if dirs[i] != "" && (das[i] == proto.ActOverwrite || das[i] == proto.ActDiscard) {
			dirAct[dirs[i]] = das[i]
		}
	}
	whole := scope != "" && valid(wholeAct)
	byDir := scope != "" && len(dirAct) > 0
	// The scope's held changes are read once, here: the digest check and the expansion of a whole-scope or
	// folded-directory decision work on the same list, so a change reported in between is not decided unseen.
	var scopeHeld []proto.HeldItem
	if whole || byDir {
		s.mu.Lock()
		if rep := s.reports[devID]; rep != nil {
			for _, it := range rep.held[f.ID] {
				if it.Scope == scope {
					scopeHeld = append(scopeHeld, it)
				}
			}
		}
		s.mu.Unlock()
		sortHeld(scopeHeld)
		// A dialog drawn from other contents (a posted snap that differs from the scope's digest now) decides
		// nothing, not even its single rows when the form mixes them with a whole decision: the approver chose them
		// together with what is no longer there. A form of single rows only is not bound to the digest, since each
		// row carries its own version check. A post without snap (a page drawn before the field existed) keeps the
		// older rule of the seen seq only.
		if snap := r.FormValue("snap"); snap != "" && snap != heldSnap(scopeHeld) {
			http.Redirect(w, r, "/folders/"+strconv.FormatInt(f.ID, 10)+"?dir="+url.QueryEscape(strings.TrimSpace(r.FormValue("dir")))+"&held="+strconv.FormatInt(devID, 10)+keepDeleted(r), http.StatusSeeOther)
			return nil
		}
	}
	// batch decides on every held change of the scope that the server has not changed since the dialog was drawn and
	// to which pick gives an action; like the whole-scope buttons it replaces a decision still waiting for the device.
	batch := func(pick func(path string) string) {
		for _, it := range scopeHeld {
			if act := pick(it.Path); act != "" {
				if sq := s.serverSeq(f.ID, it.Path); sq <= seen {
					acts = append(acts, proto.Action{Folder: f.ID, Path: it.Path, Action: act, Expect: &sq, Size: it.Size, MtimeNs: it.MtimeNs, Save: save})
				}
			}
		}
	}
	if whole {
		batch(func(string) string { return wholeAct })
	} else {
		rows, as := r.PostForm["r"], r.PostForm["a"]
		for i := 0; i < len(rows) && i < len(as); i++ {
			parts := strings.SplitN(rows[i], "\t", 4)
			if len(parts) != 4 || !valid(as[i]) {
				continue
			}
			exp, _ := strconv.ParseInt(parts[0], 10, 64)
			size, _ := strconv.ParseInt(parts[1], 10, 64)
			mtime, _ := strconv.ParseInt(parts[2], 10, 64)
			acts = append(acts, proto.Action{Folder: f.ID, Path: parts[3], Action: as[i], Expect: &exp, Size: size, MtimeNs: mtime, Save: save})
		}
		if byDir {
			batch(func(p string) string {
				for i := strings.LastIndexByte(p, '/'); i > 0; i = strings.LastIndexByte(p[:i], '/') {
					if act, ok := dirAct[p[:i]]; ok {
						return act
					}
				}
				return ""
			})
		}
	}
	s.mu.Lock()
	rep := s.reportLocked(devID)
	if rep.actions == nil {
		rep.actions = map[actionKey]pendingAction{}
	}
	now := s.now()
	for _, a := range acts {
		rep.actions[actionKey{a.Folder, a.Path}] = pendingAction{Action: a, at: now}
	}
	s.mu.Unlock()
	if len(acts) > 0 {
		s.broadcast() // wakes the device's poll and the open pages
	}
	http.Redirect(w, r, "/folders/"+strconv.FormatInt(f.ID, 10)+"?dir="+url.QueryEscape(strings.TrimSpace(r.FormValue("dir")))+"&held="+strconv.FormatInt(devID, 10)+keepDeleted(r), http.StatusSeeOther)
	return nil
}

// wcAckHandler confirms the default write rule of a folder (design 2.8.11: "keep the default").
func (s *Server) wcAckHandler(w http.ResponseWriter, r *http.Request) error {
	f, err := s.loadFolder(r)
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(`UPDATE folders SET wc_ack=1 WHERE id=?`, f.ID); err != nil {
		return err
	}
	s.uiBump()
	// The pages send no Referer (Referrer-Policy), so the form carries the page it was clicked on in `back`; a user
	// who clears the reminders one by one from the bell stays where they are. Anything but a local path is ignored.
	dest := "/folders/" + strconv.FormatInt(f.ID, 10)
	if b := r.FormValue("back"); localPath(b) {
		dest = b
	}
	http.Redirect(w, r, dest, http.StatusSeeOther)
	return nil
}

// localPath reports whether p is a path of this server (so a redirect to it cannot leave the site or split a header).
func localPath(p string) bool {
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.Contains(p, `\`) {
		return false
	}
	for _, c := range p {
		if c < 0x20 || c == 0x7f {
			return false
		}
	}
	return true
}

// heldRowView is one held change as the decision dialog shows it.
type heldRowView struct {
	Path, Kind, Reason, Note string
	Size, MtimeNs, At, Mtime int64
	BaseSeq, CurSeq          int64
	CurDevice                string
	CurTime, BaseTime        int64 // when the current and the base version were written
	CurGone, Changed         bool
	CanUpload, Waiting       bool
	Field                    string // the value of the row's r field
	Dir                      bool   // a folded directory (Path without the trailing slash) of N held changes
	N                        int
}

type heldGroupView struct {
	Scope, Path, Reason, Other string
	Snap                       string // heldSnap of the scope's changes
	Rows                       []heldRowView
	Total                      int
	Decided                    int  // how many of Total have a decision waiting for the device
	Folded                     bool // the rows are folded by directory
}

type heldDevView struct {
	DeviceID int64
	Device   string
	Online   bool
	Seen     int64 // the folder's latest seq when drawn
	Groups   []heldGroupView
}

// heldView draws the decision dialog's data for one device of a folder.
func (s *Server) heldView(folder, devID int64) (*heldDevView, error) {
	var name string
	if err := s.db.QueryRow(`SELECT name FROM devices WHERE id=?`, devID).Scan(&name); err != nil {
		return nil, nil
	}
	db, err := s.folderDB(folder)
	if err != nil {
		return nil, err
	}
	rules, err := folderWC(s.db, folder)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	var reported []proto.HeldItem
	waiting := map[string]bool{}
	online := false
	if rep := s.reports[devID]; rep != nil {
		reported = rep.held[folder] // reports replace the slice; only the grouped copies are sorted
		now := s.now()
		online = rep.online(now)
		for k, a := range rep.actions {
			if k.folder == folder && now.Sub(a.at) < waitingFor {
				waiting[k.path] = true
			}
		}
	}
	s.mu.Unlock()
	v := &heldDevView{DeviceID: devID, Device: name, Online: online, Seen: metaInt(db, "next_seq") - 1}
	idx := map[string]int{}
	var groups [][]proto.HeldItem
	for _, it := range reported {
		i, ok := idx[it.Scope]
		if !ok {
			i = len(groups)
			idx[it.Scope] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], it)
	}
	for _, items := range groups {
		first := items[0]
		g := heldGroupView{Scope: first.Scope, Path: heldScopePath(rules, first.Scope, first.Path), Reason: first.Reason, Total: len(items)}
		if g.Reason == "owner" {
			if rule := ruleFor(rules, pp.Key(first.Path)); rule.Mode == proto.ModeExclusive {
				g.Reason, g.Other = "exclusive", rule.Device
			} else {
				g.Other = lastOtherWriter(db, name, g.Scope)
			}
		}
		sortHeld(items)
		g.Snap = heldSnap(items)
		k := heldFoldDepth(items, g.Path)
		g.Folded = k > 0
		for _, it := range items {
			if waiting[it.Path] {
				g.Decided++
			}
			if dir := dirAt(it.Path, k); dir != "" {
				if n := len(g.Rows); n > 0 && g.Rows[n-1].Dir && g.Rows[n-1].Path == dir {
					g.Rows[n-1].N++
					g.Rows[n-1].Waiting = g.Rows[n-1].Waiting && waiting[it.Path]
				} else {
					g.Rows = append(g.Rows, heldRowView{Path: dir, Dir: true, N: 1, Waiting: waiting[it.Path]})
				}
				continue
			}
			if len(g.Rows) >= maxHeldRows {
				continue
			}
			row := heldRowView{Mtime: it.MtimeNs / 1e9, Path: it.Path, Kind: it.Kind, Reason: it.Reason, Note: it.Note, Size: it.Size, MtimeNs: it.MtimeNs, At: it.At, BaseSeq: it.BaseSeq, Waiting: waiting[it.Path]}
			var hash []byte
			if err := db.QueryRow(`SELECT seq, hash, device, created_at FROM files WHERE path=?`, it.Path).Scan(&row.CurSeq, &hash, &row.CurDevice, &row.CurTime); err == nil {
				row.CurGone = hash == nil
			}
			row.Changed = row.CurSeq != it.BaseSeq
			if !row.Changed {
				row.BaseTime = row.CurTime
			} else if it.BaseSeq > 0 {
				db.QueryRow(`SELECT created_at FROM versions WHERE path=? AND seq=?`, it.Path, it.BaseSeq).Scan(&row.BaseTime)
			}
			row.CanUpload = !row.Changed && it.Reason != "type"
			row.Field = strconv.FormatInt(row.CurSeq, 10) + "\t" + strconv.FormatInt(it.Size, 10) + "\t" + strconv.FormatInt(it.MtimeNs, 10) + "\t" + it.Path
			g.Rows = append(g.Rows, row)
		}
		v.Groups = append(v.Groups, g)
	}
	return v, nil
}

// heldFoldDepth folds the path-sorted items of one scope for the decision dialog (design 2.8.11: at most maxHeldRows rows,
// more are folded by directory). It returns the deepest k such that showing every path with more than k components
// as its directory of k components gives at most maxHeldRows rows; 0 when the paths fit unfolded, or when even the
// first level under the scope does not fit (the dialog then draws the first maxHeldRows rows). The paths under one
// directory are contiguous in sorted order. Each unfolded item counts separately, so once no path is deep enough
// to fold, the row count is len(items) and the search ends.
func heldFoldDepth(items []proto.HeldItem, scope string) int {
	if len(items) <= maxHeldRows {
		return 0
	}
	base := 0
	if scope != "" {
		base = strings.Count(scope, "/") + 1
	}
	k := 0
	for d := base + 1; ; d++ {
		rows, lastDir := 0, ""
		for _, it := range items {
			dir := dirAt(it.Path, d)
			if dir == "" || dir != lastDir {
				rows++
				if rows > maxHeldRows {
					return k
				}
			}
			lastDir = dir
		}
		if rows > 1 { // one directory row for all of them says no more than the whole-scope buttons
			k = d
		}
	}
}

// dirAt is the directory of the first d components of p, or "" when p has no more than d components.
func dirAt(p string, d int) string {
	if d <= 0 {
		return ""
	}
	i := -1
	for n := 0; n < d; n++ {
		j := strings.IndexByte(p[i+1:], '/')
		if j < 0 {
			return ""
		}
		i += j + 1
	}
	if i == len(p)-1 {
		return ""
	}
	return p[:i]
}
