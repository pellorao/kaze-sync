package client

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"maps"
	"path"
	"slices"

	cfs "kaze-sync/internal/client/fs"
	"kaze-sync/internal/client/place"
	"kaze-sync/internal/proto"
	pp "kaze-sync/internal/proto/path"
)

// Results of applying one server entry.
type applied int

const (
	done  applied = iota // applied, or nothing to do here (excluded, echo, local changes that Scan resolves)
	hold                 // could not be applied now: keep the cursor behind it
	later                // needs another entry of the same page first
)

// Pull applies the server's changes after the saved cursor (design 5.5). Three
// passes per page: case-only renames, additions and modifications, deletions.
// The cursor stays behind the first entry that could not be applied.
func (f *Folder) Pull(ctx context.Context) (Report, error) {
	var rep Report
	f.savedTS = ""
	f.pullErrs, f.sink, f.pendingDown, f.linkProbe, f.bareProbe = nil, &f.pullErrs, 0, 0, false
	defer func() { f.sink = &f.errs }()
	if !f.ready {
		f.finish(&rep)
		return rep, nil
	}
	if err := f.checkEpoch(); err != nil {
		return rep, err
	}
	dels, err := f.DB.heldDeletes()
	if err != nil {
		return rep, err
	}
	live := make(map[string]bool, len(dels)) // what is known of the server's state of the held deletions
	for p := range dels {
		live[p] = f.heldLive[p]
	}
	f.heldLive = live
	deleted := map[string]bool{} // the held deletions the server has deleted too, with whether the exclusion rules did
	cursor := f.DB.metaInt("cursor")
	since, held, bar := cursor, int64(0), int64(0)
	// The cursor of the last page is saved late (unsavedCursor): with the scan cursor in one transaction when both move, as
	// they sit on one page. It is saved before anything reads it from the database (settleHeld) and on every way out.
	var unsavedCursor int64
	saveCursor := func() error {
		if unsavedCursor == 0 {
			return nil
		}
		err := f.DB.setMeta("cursor", unsavedCursor)
		unsavedCursor = 0
		return err
	}
	for more := true; more && err == nil; {
		var page proto.ChangesResp
		if page, err = f.API.Changes(ctx, f.ID, since); err != nil {
			break
		}
		if err = f.applyPage(ctx, page.Entries, &held, &bar, deleted); err != nil {
			break
		}
		since, more = page.Cursor, page.More
		keep := keepCursor(since, held, bar)
		if keep > cursor {
			if more {
				if err = f.DB.setMeta("cursor", keep); err != nil {
					break
				}
			} else {
				unsavedCursor = keep
			}
			cursor = keep
		}
	}
	if err == nil {
		f.seen = since
		err = f.retryUnlinked(ctx)
	}
	if err == nil && (len(dels) > 0 || len(deleted) > 0) { // settleHeld reads and moves the cursor in the database
		err = saveCursor()
	}
	if err == nil {
		var thawed bool
		thawed, err = f.settleHeld(ctx, dels, deleted)
		// The deletions bar stood for are settled: the cursor goes on, unless a thaw sent it back.
		if keep := keepCursor(since, held, 0); err == nil && bar > 0 && !thawed && keep > f.DB.metaInt("cursor") {
			err = f.DB.setMeta("cursor", keep)
		}
	}
	if err == nil && held == 0 && !f.sinceHeldBack() {
		// Nothing unsent is known in a scope with no since yet, and the cursor is whole: what is on disk was either sent or came with this Pull, so a
		// change made after now began at this cursor. (A change in the moments of the Pull itself is the one the
		// base check, not the since, still catches.) Without this the first edit after a Pull would carry an old since.
		c := unsavedCursor
		if c == 0 {
			c = f.DB.metaInt("cursor")
		}
		if c != f.DB.metaInt("scanc") {
			if unsavedCursor != 0 {
				f.DB.setMetas(map[string]any{"cursor": c, "scanc": c})
				unsavedCursor = 0
			} else {
				f.DB.setMeta("scanc", c)
			}
		}
	}
	if serr := saveCursor(); err == nil {
		err = serr
	}
	waiting := 0 // entries held for files in use wait for the slow schedule, not the quick retry
	for _, e := range f.pullErrs {
		if e.Kind == proto.KindInUse {
			waiting++
		}
	}
	f.retry = f.retry || f.pendingDown > waiting
	f.finish(&rep)
	return rep, err
}

// keepCursor is the cursor a Pull that has read up to since saves: before the earliest entry it holds (held), and
// before the earliest held deletion it found the server deleted too until that is settled (bar); 0 is none.
func keepCursor(since, held, bar int64) int64 {
	for _, b := range []int64{held, bar} {
		if b > 0 {
			since = min(since, b-1)
		}
	}
	return since
}

// earliest lowers *seq, 0 for none, to s.
func earliest(seq *int64, s int64) {
	if *seq == 0 || s < *seq {
		*seq = s
	}
}

// settleHeld drops the held deletions whose path the server has deleted too (design 2.8.6): neither end has the file,
// so nothing is left to decide. What the server holds comes from the pages of this Pull (deleted), else from a probe
// of the paths it is not known for (probeBatch); a path the server still has is not asked again in this run, since
// its deletion would come in a page. Asking does not wait for the tombstone: a cursor that went past it (a client
// before this check skipped it in the frozen scope) never reads it again. Only the held row and the base go; the file
// system is not touched, so a file put back meanwhile stays and is sent as a new one. The base stays where the
// exclusion rules deleted the file, as for any such deletion (applyDeleted). The scopes left with nothing held are
// thawed in the same transaction, and their skipped entries count as pending until the next Pull reads them. It
// reports whether it thawed any.
func (f *Folder) settleHeld(ctx context.Context, dels map[string]heldDel, deleted map[string]bool) (bool, error) {
	var ask []string
	for p := range dels {
		if _, seen := deleted[p]; !seen && !f.heldLive[p] {
			ask = append(ask, p)
		}
	}
	slices.Sort(ask)
	for len(ask) > 0 {
		n := probeBatch(ask, dels, f.bareProbe)
		res, err := f.probe(ctx, true, ask[:n]...)
		if err != nil {
			return false, err
		}
		for i, r := range res {
			switch {
			case r.Status == proto.StatusOK: // deleting a tombstone, or nothing, succeeds and changes nothing
				f.bareProbe = f.bareProbe || bareAnswer(r)
				deleted[ask[i]] = r.Current != nil && r.Current.Excluded
			case r.Current != nil:
				f.heldLive[ask[i]] = true
				if bareAnswer(r) {
					f.bareProbe = true // a file with content and no block list: the server knows Probe
				}
			}
		}
		ask = ask[n:]
	}
	if len(deleted) == 0 {
		return false, nil
	}
	keepBase := make(map[string]bool, len(deleted))
	for p, excl := range deleted {
		keepBase[p] = excl || f.excluded(p)
	}
	done, free, low, err := f.DB.settleHeld(slices.Collect(maps.Keys(deleted)), keepBase, dels, f.frozen, f.unsentScopes())
	if err != nil {
		return false, err
	}
	for _, p := range done {
		delete(f.heldLive, p)
	}
	if len(free) > 0 {
		f.thawed(free, low)
		f.pendingDown++ // the thawed scopes are read again from their freeze: not in step until then
	}
	return len(free) > 0, nil
}

// probeBatch is how many leading paths of ask go into one probe: at most proto.MaxCommitOps, and unless it is the
// first one alone, within a share of proto.MaxJSONBody for the request (a path escapes to at most six times its
// length) and proto.MaxCommitBlocks for the block lists of the conflicts that answer it, as the bases tell them.
//
// Until a conflict has shown the server answers a probe without block lists (bare), every probe is one path: a server
// before the Probe field returns the whole current list, of a file that may be far larger than its base.
func probeBatch(ask []string, dels map[string]heldDel, bare bool) int {
	if !bare {
		return min(1, len(ask))
	}
	n, size, blocks := 0, 0, int64(0)
	for n < len(ask) && n < proto.MaxCommitOps {
		size += 6*len(ask[n]) + 100
		blocks += (dels[ask[n]].size + proto.BlockSize - 1) / proto.BlockSize
		if n > 0 && (size > proto.MaxJSONBody/2 || blocks > int64(maxCommitBlocks)) {
			break
		}
		n++
	}
	return n
}

// bareAnswer reports whether a probe result shows the server knows Probe: a conflict with content and no block list,
// or an ok with the tombstone (an older server attaches no entry to an ok). An empty file shows nothing either way.
func bareAnswer(r proto.Result) bool {
	if r.Current == nil {
		return false
	}
	return r.Status == proto.StatusOK || r.Status == proto.StatusConflict && r.Current.Size > 0 && len(r.Current.Blocks) == 0
}

func (f *Folder) excluded(p string) bool { return f.Matcher.ExcludedPath(p, false) || builtinPath(p) }

// applyPage applies one page of the server's changes. held is the earliest entry it holds. deleted collects the held
// deletions the page shows the server deleted too, with whether the exclusion rules did it (settleHeld), and bar the
// earliest of them: the cursor is not saved past such a deletion before it is settled, as that flag is not to be had
// again.
func (f *Folder) applyPage(ctx context.Context, entries []proto.Entry, held, bar *int64, deleted map[string]bool) error {
	var adds, dels []proto.Entry
	for _, e := range entries {
		if f.frozenPath(e.Path) { // a frozen scope takes nothing from the server until it is decided (design 2.8.5)
			if _, ok := f.heldLive[e.Path]; ok { // but what it holds at a held deletion is noted (design 2.8.6)
				f.heldLive[e.Path] = e.Hash != nil
				if e.Hash == nil {
					deleted[e.Path] = e.Excluded
					earliest(bar, e.Seq)
				} else {
					delete(deleted, e.Path)
				}
			}
			continue
		}
		if e.Hash == nil {
			dels = append(dels, e)
		} else {
			adds = append(adds, e)
		}
	}
	if f.CaseFold {
		adds, dels = f.mergeRenames(adds, dels)
	}
	var again []proto.Entry
	check := func(e proto.Entry, r applied) {
		if r == hold {
			earliest(held, e.Seq)
		}
		if r != done {
			f.pendingDown++
		}
	}
	var q fetchQueue
	flush := func() error {
		for _, j := range f.fetchBatch(ctx, q.jobs) {
			r, err := f.finishLive(ctx, j.e, j.err)
			if err != nil {
				return err
			}
			if r == later {
				again = append(again, j.e)
			} else {
				check(j.e, r)
			}
		}
		q = fetchQueue{}
		return nil
	}
	for _, e := range adds {
		r, job, err := f.prepareLive(e)
		if err != nil {
			return err
		}
		if job == nil {
			if r == later {
				again = append(again, e)
			} else {
				check(e, r)
			}
			continue
		}
		if e.Link { // one block, but made by one call of its own, and the queue's files are written by workers
			if err := flush(); err != nil {
				return err
			}
			job.err = f.fetch(ctx, &job.e, job.src, job.expect)
			if r, err = f.finishLive(ctx, e, job.err); err != nil {
				return err
			}
			check(e, r)
			continue
		}
		if !q.fits(e) { // too big to share a request with others (or the queue is full): the queue goes first
			if err := flush(); err != nil {
				return err
			}
		}
		if !q.fits(e) {
			job.err = f.fetch(ctx, &job.e, job.src, job.expect)
			if r, err = f.finishLive(ctx, e, job.err); err != nil {
				return err
			}
			check(e, r)
			continue
		}
		q.add(job)
	}
	if err := flush(); err != nil {
		return err
	}
	for _, e := range dels {
		r, err := f.applyDeleted(e)
		if err != nil {
			return err
		}
		check(e, r)
	}
	for _, e := range again {
		r, err := f.applyLive(ctx, e)
		if err != nil {
			return err
		}
		if r == later {
			r = hold
		}
		check(e, r)
	}
	if f.changed {
		f.rejected, f.changed = nil, false // the server moved on: ask again about refused files
	}
	return nil
}

// mergeRenames turns a deletion and an addition with the same key into a
// rename of the local file, so that a case-insensitive file system never
// holds the new name on top of the old one (design 5.5, pass 1).
func (f *Folder) mergeRenames(adds, dels []proto.Entry) ([]proto.Entry, []proto.Entry) {
	gone := map[string]int{}
	for i, d := range dels {
		gone[pp.Key(d.Path)] = i
	}
	var keepAdds []proto.Entry
	drop := map[int]bool{}
	for _, a := range adds {
		i, ok := gone[pp.Key(a.Path)]
		if !ok || dels[i].Path == a.Path || drop[i] || !f.renameLocal(dels[i].Path, a) {
			keepAdds = append(keepAdds, a)
			continue
		}
		drop[i] = true
	}
	var keepDels []proto.Entry
	for i, d := range dels {
		if !drop[i] {
			keepDels = append(keepDels, d)
		}
	}
	return keepAdds, keepDels
}

func (f *Folder) renameLocal(from string, a proto.Entry) bool {
	row, ok, err := f.DB.get(from)
	if err != nil || !ok || !bytes.Equal(row.Hash, a.Hash[:]) || row.Link != a.Link || f.excluded(a.Path) {
		return false
	}
	if st, err := f.FS.Stat(from); err != nil || !consistent(row, st) {
		return false
	}
	if err := f.FS.Rename(from, a.Path); err != nil {
		return false
	}
	row.Path, row.Key, row.Seq = a.Path, pp.Key(a.Path), a.Seq
	f.changed = true
	return f.DB.apply([]localRow{row}, []string{from}) == nil
}

// applyLive applies an added or modified file.
func (f *Folder) applyLive(ctx context.Context, e proto.Entry) (applied, error) {
	r, job, err := f.prepareLive(e)
	if job == nil || err != nil {
		return r, err
	}
	return f.finishLive(ctx, e, f.fetch(ctx, &job.e, job.src, job.expect))
}

// prepareLive decides what to do with an added or modified file. It returns the outcome, or a job for the
// download when the file must be fetched.
func (f *Folder) prepareLive(e proto.Entry) (applied, *fetchJob, error) {
	f.DB.dropUnlinked(e.Path) // a link that fails again is recorded again
	if f.excluded(e.Path) {
		return done, nil, nil
	}
	row, have, err := f.DB.get(e.Path)
	if err != nil {
		return done, nil, err
	}
	if have && row.Seq == e.Seq {
		return done, nil, nil // our own change coming back
	}
	st, err := f.FS.Stat(e.Path)
	exists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		// Usually a file where a parent directory belongs (ENOTDIR): make room like fetch does.
		pending, cerr := f.clearAncestors(e.Path)
		switch {
		case errors.Is(cerr, errHeld):
			return done, nil, nil
		case cerr != nil:
			f.note(e.Path, proto.KindIO, cerr.Error())
			return hold, nil, nil
		case pending:
			return later, nil, nil
		default:
			f.note(e.Path, proto.KindIO, err.Error())
			return hold, nil, nil
		}
	}
	if exists && st.IsDir {
		pending, err := f.clearDir(e.Path)
		switch {
		case errors.Is(err, errHeld):
			return done, nil, nil
		case pending:
			return later, nil, nil
		case err != nil:
			f.note(e.Path, proto.KindIO, err.Error())
			return hold, nil, nil
		}
		exists = false
	}
	switch {
	case have && !exists, !have && exists:
		return done, nil, nil // a local change: Scan commits it and resolves the conflict
	case have && !consistent(row, st):
		return done, nil, nil
	}
	if have && bytes.Equal(row.Hash, e.Hash[:]) && row.Link == e.Link && (f.OS == "windows" || row.Exec == (e.Exec && !e.Link)) {
		row.Seq = e.Seq // same content: only the base moves
		return done, nil, f.DB.apply([]localRow{row}, nil)
	}
	if exists && !st.IsLink && f.inUse(e.Path) {
		f.note(e.Path, proto.KindInUse, errInUse.Error())
		return hold, nil, nil
	}
	var src *blockSrc
	if have && !row.Link && !e.Link {
		src = &blockSrc{row.Path, proto.SplitHashes(row.Blocks), row.Size}
	}
	return done, &fetchJob{e: e, src: src, expect: place.Expect{Exists: exists, Size: st.Size, MtimeNs: st.MtimeNs}}, nil
}

// finishLive turns the result of fetching an added or modified file into the outcome for the page.
func (f *Folder) finishLive(ctx context.Context, e proto.Entry, err error) (applied, error) {
	switch {
	case err == nil:
		f.changed = true
		return done, nil
	case errors.Is(err, place.ErrTargetChanged):
		f.retryFile(e.Path) // changed meanwhile: the retry scan finds it (changedDirs does not outlast the Scan that just ran)
		return done, nil
	case errors.Is(err, errWait):
		return later, nil
	case errors.Is(err, errHeld):
		return done, nil
	case isRemote(err) || ctx.Err() != nil:
		return hold, err
	case errors.Is(err, cfs.ErrLocked):
		f.note(e.Path, proto.KindInUse, err.Error())
	default:
		f.note(e.Path, proto.KindIO, err.Error())
	}
	return hold, nil
}

// applyDeleted applies a deletion.
func (f *Folder) applyDeleted(e proto.Entry) (applied, error) {
	f.DB.dropUnlinked(e.Path)
	if e.Excluded || f.excluded(e.Path) { // the rules deleted it on the server: the local copy stays (design 8.3)
		return done, nil
	}
	row, have, err := f.DB.get(e.Path)
	if err != nil || !have {
		return done, err
	}
	st, err := f.FS.Stat(e.Path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		f.changed = true
		return done, f.DB.apply(nil, []string{e.Path}) // deleted on both sides
	case err != nil:
		f.note(e.Path, proto.KindIO, err.Error())
		return hold, nil
	case !consistent(row, st):
		return done, nil // modified locally: the modification wins (Scan)
	case !st.IsLink && f.inUse(e.Path):
		f.note(e.Path, proto.KindInUse, errInUse.Error())
		return hold, nil
	}
	if err := f.FS.Remove(e.Path); err != nil {
		kind := proto.KindIO
		if errors.Is(err, cfs.ErrLocked) {
			kind = proto.KindInUse
		}
		f.note(e.Path, kind, err.Error())
		return hold, nil
	}
	f.changed = true
	for d := path.Dir(e.Path); d != "." && d != "/"; d = path.Dir(d) {
		if f.FS.Remove(d) != nil { // not empty
			break
		}
		f.unwatch(d)
	}
	return done, f.DB.apply(nil, []string{e.Path})
}

// inUse reports whether p is a SQLite database with a non-empty -wal or -journal (design 5.6).
func (f *Folder) inUse(p string) bool {
	busy := false
	for _, sfx := range []string{"-wal", "-journal"} {
		if st, err := f.FS.Stat(p + sfx); err == nil && st.Size > 0 {
			busy = true
		}
	}
	if !busy {
		return false
	}
	r, err := f.FS.Open(p)
	if err != nil {
		return false
	}
	defer r.Close()
	head := make([]byte, len(sqliteMagic))
	_, err = io.ReadFull(r, head)
	return err == nil && string(head) == sqliteMagic
}
