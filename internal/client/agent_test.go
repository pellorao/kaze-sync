package client

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cfs "kaze-sync/internal/client/fs"
	"kaze-sync/internal/proto"
)

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); {
		if ok() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func writeFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAgentSyncsMappingsIndependently(t *testing.T) {
	t.Parallel()
	e := newCEnv(t)
	e.srv.PollTimeout = 300 * time.Millisecond
	dev, api := e.newDevice()
	f1, f2, f3 := e.newFolder("One"), e.newFolder("Two"), e.newFolder("Three")
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "one", "a.txt"), "alpha")
	writeFile(t, filepath.Join(root, "two", "sub", "b.txt"), "beta")
	writeFile(t, filepath.Join(root, "three", "c.txt"), "gamma")
	e.mapFolder(dev, f1, filepath.Join(root, "one"), true)
	e.mapFolder(dev, f2, filepath.Join(root, "two"), true)
	e.mapFolder(dev, f3, filepath.Join(root, "three"), false) // not empty, not adopted: must stay untouched

	dir := t.TempDir()
	a := &Agent{Dir: dir, API: api, NewFS: cfs.OS, OS: runtime.GOOS, Stable: 0, ScanInterval: time.Hour, RetryAfter: 50 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("agent did not stop")
		}
	}()

	eventually(t, "both adopted folders to upload", func() bool {
		_, ok1 := e.serverFile(f1, "a.txt")
		_, ok2 := e.serverFile(f2, "sub/b.txt")
		return ok1 && ok2
	})
	if _, ok := e.serverFile(f3, "c.txt"); ok {
		t.Fatal("the folder that was not adopted uploaded")
	}
	if _, err := os.Stat(filepath.Join(root, "three", markerName)); err == nil {
		t.Fatal("marker written into the non-adopted directory")
	}
	if _, err := os.Stat(filepath.Join(dir, "config.json")); err != nil {
		t.Fatal("configuration not cached")
	}

	// Removing a mapping stops syncing it, deletes its marker and state, and keeps the local files.
	if st, _ := e.post("/devices/"+itoa(dev.DeviceID)+"/mapping", url.Values{"folder": {itoa(f2)}, "action": {"delete"}}); st != 303 {
		t.Fatalf("delete mapping: %d", st)
	}
	eventually(t, "the mapping to be forgotten", func() bool {
		_, err := os.Stat(filepath.Join(root, "two", markerName))
		return err != nil
	})
	if _, err := os.Stat(filepath.Join(root, "two", "sub", "b.txt")); err != nil {
		t.Fatal("local file removed with the mapping")
	}
	if _, err := os.Stat(filepath.Join(dir, "folder-"+itoa(f2)+".db")); err == nil {
		t.Fatal("state database kept")
	}
}

func TestAgentUsesCachedConfigurationOffline(t *testing.T) {
	t.Parallel()
	e := newCEnv(t)
	dev, api := e.newDevice()
	f := e.newFolder("One")
	root := filepath.Join(t.TempDir(), "one")
	writeFile(t, filepath.Join(root, "a.txt"), "alpha")
	e.mapFolder(dev, f, root, true)
	// Fetch the configuration once, then run the agent against a dead server address.
	dir := t.TempDir()
	resp, err := api.Poll(context.Background(), proto0())
	if err != nil || resp.Config == nil {
		t.Fatalf("poll: %v %+v", err, resp)
	}
	if err := writeJSON(filepath.Join(dir, "config.json"), resp.Config); err != nil {
		t.Fatal(err)
	}
	dead := &API{Base: "https://127.0.0.1:1", Token: api.Token, HC: api.HC}
	a := &Agent{Dir: dir, API: dead, NewFS: cfs.OS, OS: runtime.GOOS, Stable: 0, ScanInterval: time.Hour, RetryAfter: time.Hour}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	defer func() { cancel(); <-done }()
	eventually(t, "the marker from the cached configuration", func() bool {
		_, err := os.Stat(filepath.Join(root, markerName))
		return err == nil
	})
}

// Over 100 ms (serial run): two real agents syncing through a real server on real debounce and retry timers.
func TestAgentsPropagateChangesBothWays(t *testing.T) {
	t.Parallel()
	e := newCEnv(t)
	f := e.newFolder("One")
	var roots [2]string
	for i := range roots {
		dev, api := e.newDevice()
		roots[i] = filepath.Join(t.TempDir(), "one")
		e.mapFolder(dev, f, roots[i], true)
		a := &Agent{Dir: t.TempDir(), API: api, NewFS: cfs.OS, OS: runtime.GOOS, DeviceName: dev.Name, Stable: 0,
			ScanInterval: time.Hour, RetryAfter: 50 * time.Millisecond, Debounce: 50 * time.Millisecond}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- a.Run(ctx) }()
		t.Cleanup(func() { cancel(); <-done })
	}
	read := func(root, p string) (string, bool) {
		b, err := os.ReadFile(filepath.Join(root, p))
		return string(b), err == nil
	}
	eventually(t, "both roots to be set up", func() bool {
		_, e1 := os.Stat(filepath.Join(roots[0], markerName))
		_, e2 := os.Stat(filepath.Join(roots[1], markerName))
		return e1 == nil && e2 == nil
	})
	writeFile(t, filepath.Join(roots[0], "sub", "a.txt"), "alpha")
	eventually(t, "a new file to reach the other device", func() bool { s, ok := read(roots[1], "sub/a.txt"); return ok && s == "alpha" })
	writeFile(t, filepath.Join(roots[1], "sub", "a.txt"), "beta")
	eventually(t, "the edit to come back", func() bool { s, _ := read(roots[0], "sub/a.txt"); return s == "beta" })
	os.Remove(filepath.Join(roots[0], "sub", "a.txt"))
	eventually(t, "the deletion to arrive", func() bool { _, ok := read(roots[1], "sub/a.txt"); return !ok })
}

// pollCounter counts the long polls an agent sends.
type pollCounter struct {
	base http.RoundTripper
	n    atomic.Int64
}

func (c *pollCounter) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, "/poll") {
		c.n.Add(1)
	}
	return c.base.RoundTrip(r)
}

// A folder that cannot be synced (non-empty directory, not adopted) must not make the long poll return at once.
// Over 100 ms (serial run): counts polls over a 250 ms window to prove the poll does not spin.
func TestUnusableFolderDoesNotSpinThePoll(t *testing.T) {
	t.Parallel()
	e := newCEnv(t)
	e.srv.PollTimeout = 30 * time.Second
	dev, api := e.newDevice()
	f1, f2 := e.newFolder("One"), e.newFolder("Two")
	root1, root2 := filepath.Join(t.TempDir(), "one"), filepath.Join(t.TempDir(), "two")
	writeFile(t, filepath.Join(root1, "mine.txt"), "not yours")
	e.mapFolder(dev, f1, root1, false)
	e.mapFolder(dev, f2, root2, true)
	pc := &pollCounter{base: api.HC.Transport}
	api.HC.Transport = pc
	a := &Agent{Dir: t.TempDir(), API: api, NewFS: cfs.OS, OS: runtime.GOOS, DeviceName: dev.Name, ScanInterval: time.Hour, RetryAfter: time.Hour}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	defer func() { cancel(); <-done }()
	eventually(t, "the usable folder to be set up", func() bool {
		_, err := os.Stat(filepath.Join(root2, markerName))
		return err == nil
	})
	time.Sleep(250 * time.Millisecond)
	if n := pc.n.Load(); n > 6 {
		t.Fatalf("%d polls in a quarter second: the poll spins", n)
	}
}

// A status report postponed by statusEvery must not leave a stale wake time behind: nextWake would stay zero and the loop would spin.
func TestStaleStatusRetryDoesNotSpinTheLoop(t *testing.T) {
	t.Parallel()
	a := &Agent{runners: map[int64]*runner{1: {}}}
	canceled := false
	a.cancel, a.sig, a.pollAt = func() { canceled = true }, "outdated", time.Now()
	a.statusChanged()
	if a.statusAt.IsZero() || canceled {
		t.Fatal("the report should be postponed")
	}
	a.pollAt = time.Now().Add(-statusEvery)
	a.statusChanged() // the poll is no longer running (nobody restarts it here), so the due retry is consumed
	if !canceled || !a.statusAt.IsZero() {
		t.Fatalf("canceled=%v statusAt=%v", canceled, a.statusAt)
	}
	if d := a.nextWake(); d < time.Minute {
		t.Fatalf("nextWake %v: the loop would spin", d)
	}
}

// busyFS fails the first n opens of a.txt with ErrLocked and counts them (a file another program holds open).
type busyFS struct {
	cfs.FS
	n, opens atomic.Int64
}

func (b *busyFS) Open(p string) (io.ReadCloser, error) {
	if p == "a.txt" {
		b.opens.Add(1)
		if b.n.Add(-1) >= 0 {
			return nil, fmt.Errorf("open a.txt: %w", cfs.ErrLocked)
		}
	}
	return b.FS.Open(p)
}

// A locked file is retried on the slow schedule (design 5.7): as often as it has steps, then left to the periodic scan.
// Over 100 ms (serial run): each case waits 100 ms after the slow schedule to show no extra retry.
func TestAgentRetriesLockedFilesOnTheSlowSchedule(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		steps      int
		locked     int64
		wantOpens  int64
		wantSynced bool
	}{{3, 2, 4, true}, {1, 5, 2, false}} {
		e := newCEnv(t)
		e.srv.PollTimeout = 300 * time.Millisecond
		dev, api := e.newDevice()
		f := e.newFolder("One")
		e.mapFolder(dev, f, "/mem", true)
		b := &busyFS{FS: cfs.NewMem(cfs.MemOptions{})}
		b.n.Store(tc.locked)
		putFile(t, b.FS, "a.txt", []byte("alpha"))
		slow := make([]time.Duration, tc.steps)
		for i := range slow {
			slow[i] = 20 * time.Millisecond
		}
		a := &Agent{Dir: t.TempDir(), API: api, NewFS: func(string) cfs.FS { return b }, OS: runtime.GOOS, ScanInterval: time.Hour, RetryAfter: time.Hour, SlowRetry: slow}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- a.Run(ctx) }()
		eventually(t, "the retries", func() bool { return b.opens.Load() >= tc.wantOpens })
		time.Sleep(100 * time.Millisecond) // a retry beyond the schedule would show now
		if _, ok := e.serverFile(f, "a.txt"); ok != tc.wantSynced || b.opens.Load() != tc.wantOpens {
			t.Errorf("steps %d: synced %v, opens %d; want %v, %d", tc.steps, ok, b.opens.Load(), tc.wantSynced, tc.wantOpens)
		}
		cancel()
		<-done
	}
}

// A steady stream of events must not postpone the scan beyond MaxWait from the first pending event.
func TestDebounceIsCappedByMaxWait(t *testing.T) {
	t.Parallel()
	c := schedConf{Debounce: 2 * time.Second, MaxWait: 10 * time.Second}
	r := &schedule{}
	t0 := time.Unix(1000, 0)
	for i := 0; i <= 30; i++ { // an event every second
		r.event(c, "d", t0.Add(time.Duration(i)*time.Second))
		if limit := t0.Add(10 * time.Second); r.debounceAt.After(limit) {
			t.Fatalf("event %d: scan at +%v, beyond the cap", i, r.debounceAt.Sub(t0))
		}
	}
	// a quiet folder still waits only Debounce
	r2 := &schedule{}
	r2.event(c, "d", t0)
	if got := r2.debounceAt.Sub(t0); got != 2*time.Second {
		t.Fatalf("single event: scan at +%v, want +2s", got)
	}
	// after the dirty set is taken, the next burst starts a new window
	r.dirty = nil
	r.event(c, "d", t0.Add(100*time.Second))
	if got := r.debounceAt.Sub(t0.Add(100 * time.Second)); got != 2*time.Second {
		t.Fatalf("new burst: scan at +%v, want +2s", got)
	}
}

// A scan that leaves a too-young file for later must not lose that retry when the next task is a pull
// (the peer's commit wakes the poll): the file still goes up soon after it becomes stable.
// Over 100 ms (serial run): wall-clock Stable of 600 ms must pass before the file may go up.
func TestUnstableFileIsNotForgottenAfterAPullOnlyTask(t *testing.T) {
	t.Parallel()
	e := newCEnv(t)
	f := e.newFolder("One")
	e.setRule(f, simRule{Mode: proto.ModeFree}, nil) // not about write control: in a single-writer scope the peer's write would make x.txt stale, rightly (design 2.8.3)
	var roots [2]string
	for i := range roots {
		dev, api := e.newDevice()
		roots[i] = filepath.Join(t.TempDir(), "one")
		e.mapFolder(dev, f, roots[i], true)
		a := &Agent{Dir: t.TempDir(), API: api, NewFS: cfs.OS, OS: runtime.GOOS, DeviceName: dev.Name,
			ScanInterval: time.Hour, RetryAfter: 300 * time.Millisecond, Debounce: 50 * time.Millisecond}
		if i == 0 {
			a.Stable = 600 * time.Millisecond
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- a.Run(ctx) }()
		t.Cleanup(func() { cancel(); <-done })
	}
	eventually(t, "both roots to be set up", func() bool {
		_, e1 := os.Stat(filepath.Join(roots[0], markerName))
		_, e2 := os.Stat(filepath.Join(roots[1], markerName))
		return e1 == nil && e2 == nil
	})
	time.Sleep(300 * time.Millisecond) // the first full scans are over
	writeFile(t, filepath.Join(roots[0], "x.txt"), "young")
	time.Sleep(150 * time.Millisecond)                     // device 0 has scanned and found x.txt too young
	writeFile(t, filepath.Join(roots[1], "y.txt"), "peer") // its commit wakes device 0 with a pull-only task
	eventually(t, "the peer's file to arrive", func() bool { _, err := os.Stat(filepath.Join(roots[0], "y.txt")); return err == nil })
	start := time.Now()
	for time.Since(start) < 4*time.Second {
		if b, err := os.ReadFile(filepath.Join(roots[1], "x.txt")); err == nil && string(b) == "young" {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("x.txt never reached the other device: the retry was lost")
}

// A folder whose state database cannot be opened has no runner; the poll must not wait for it and spin.
// Over 100 ms (serial run): counts polls over a 250 ms window to prove the poll does not spin.
func TestUnopenableFolderStateDoesNotSpinThePoll(t *testing.T) {
	t.Parallel()
	e := newCEnv(t)
	e.srv.PollTimeout = 30 * time.Second
	dev, api := e.newDevice()
	f1, f2 := e.newFolder("One"), e.newFolder("Two")
	root1, root2 := filepath.Join(t.TempDir(), "one"), filepath.Join(t.TempDir(), "two")
	e.mapFolder(dev, f1, root1, true)
	e.mapFolder(dev, f2, root2, true)
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "folder-"+itoa(f1)+".db"), 0o755); err != nil { // the database path is a directory
		t.Fatal(err)
	}
	pc := &pollCounter{base: api.HC.Transport}
	api.HC.Transport = pc
	a := &Agent{Dir: dir, API: api, NewFS: cfs.OS, OS: runtime.GOOS, DeviceName: dev.Name, ScanInterval: time.Hour, RetryAfter: time.Hour}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	defer func() { cancel(); <-done }()
	eventually(t, "the other folder to be set up", func() bool {
		_, err := os.Stat(filepath.Join(root2, markerName))
		return err == nil
	})
	time.Sleep(250 * time.Millisecond)
	if n := pc.n.Load(); n > 6 {
		t.Fatalf("%d polls in a quarter second: the poll spins", n)
	}
}

// A task is reported as "syncing" only after it has run for syncingAfter: a scan of a file rewritten every half
// minute lasts a fraction of a second, and reporting it keeps the overview on "syncing" until the next poll restart.
func TestSyncingIsReportedForLongTasksOnly(t *testing.T) {
	t.Parallel()
	a := &Agent{runners: map[int64]*runner{1: {busy: true, busyAt: time.Now()}}}
	if st := a.states()[0].State; st != "idle" {
		t.Fatalf("a task that has just started is reported as %q", st)
	}
	a.runners[1].busyAt = time.Now().Add(-syncingAfter - time.Second)
	if st := a.states()[0].State; st != "syncing" {
		t.Fatalf("a long task is reported as %q", st)
	}
	a.runners[1].busy = false
	if st := a.states()[0].State; st != "idle" {
		t.Fatalf("an idle folder is reported as %q", st)
	}
	// The loop wakes when a running task turns three seconds old, to send the new status.
	a.runners[1].busy, a.runners[1].busyAt = true, time.Now()
	if w := a.nextWake(); w > syncingAfter || w < syncingAfter-time.Second {
		t.Fatalf("next wake in %v, want about %v", w, syncingAfter)
	}
}

// A skipped entry (a symlink Windows cannot create, a junction, a non UTF-8 name) is a standing warning the user
// has accepted: it must not hold back last_synced_at. Real errors, locked files, held changes and pending
// transfers still do.
func TestSkippedWarningsDoNotBlockLastSynced(t *testing.T) {
	t.Parallel()
	skip := proto.FileError{Path: "l", Kind: proto.KindSkipped}
	cases := []struct {
		name string
		rep  Report
		want bool
	}{
		{"clean", Report{}, true},
		{"skipped only", Report{Errors: []proto.FileError{skip, skip}}, true},
		{"io", Report{Errors: []proto.FileError{skip, {Kind: proto.KindIO}}}, false},
		{"rejected", Report{Errors: []proto.FileError{{Kind: proto.KindRejected}}}, false},
		{"folder", Report{Errors: []proto.FileError{{Kind: proto.KindFolder}}}, false},
		{"in use", Report{Errors: []proto.FileError{{Kind: proto.KindInUse}}}, false},
		{"pending up", Report{Errors: []proto.FileError{skip}, PendingUp: 1}, false},
		{"pending down", Report{PendingDown: 1}, false},
		{"held", Report{Held: 1}, false},
	}
	for _, c := range cases {
		if got := c.rep.Synced(); got != c.want {
			t.Errorf("%s: Synced() = %v, want %v", c.name, got, c.want)
		}
	}
}

// A folder whose state could not be opened and that then left the configuration must not keep its retry entry:
// the entry's due time is in the past, so nextWake would return 0 and the loop would spin.
func TestRemovedFolderLeavesNoOpenRetry(t *testing.T) {
	t.Parallel()
	a := &Agent{runners: map[int64]*runner{}, openRetry: map[int64]*openFail{7: {at: time.Now().Add(-time.Second)}}}
	a.cfg = proto.Config{Folders: []proto.FolderConfig{}}
	a.applyConfig()
	if len(a.openRetry) != 0 {
		t.Fatalf("openRetry = %v", a.openRetry)
	}
	if w := a.nextWake(); w == 0 {
		t.Fatal("nextWake spins")
	}
}
