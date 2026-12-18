package client

// Bounded exhaustive check of the single-writer protocol (design 2.8.3 to 2.8.6, 2.8.12): two devices map one folder
// whose root is one single-writer scope, and every script of at most mcSteps steps per device over a small alphabet
// runs against the real client engine and the real server in the process. The random simulation (sim_test.go)
// samples long runs with many settings; this test tries every short run of the case where two devices write the same
// scope, the one where the since, the freeze and the ownership check meet. The checks are the simulation's: the log
// of accepted commits against the ownership rules, and also every refused commit against them (sim_wc_test.go); the
// since of every commit against the cursor its change began at; a pull never touches a frozen scope; and after
// settle, convergence, no data loss, no conflict copies and nothing left held.
//
// Steps of a device: 'a' and 'b' write a.txt or b.txt (each write a new content), 'y' writes b.txt with an mtime of
// now, which the scans leave alone as too fresh (Folder.Stable, mcStable) until settle, 's' syncs (Scan, then Pull), 'u'
// and 'd' decide the first held change (upload; discard, keeping the local copy in .syncsaved), 'r' restarts the
// engine. One more step, 't', lets the write window pass; it belongs to no device and comes at most once. Each script
// runs under write_window 0 (only the version condition) and 600 seconds (the time window holds until a 't'). With
// crashes, every script also runs once per HTTP request of its steps, crashing before the request is sent and,
// separately, after the server handled it and before the answer arrives (the crash-at-every-call sweep of sim_test.go
// covers the file system calls).
//
// Reductions, none of which drops a distinct run: within a device, the local steps between two network steps come
// at most once each and in a fixed order (mcLocalOrder), as they commute; a local step never directly follows a step
// of the other device (or a 't'), unless both are local and the other device is the first, as a local step commutes
// with everything the other device does, so such a pair runs as the swapped one; 'r' needs an earlier network step and
// a decision an earlier sync of the device, else they change nothing; a 't' first or last changes nothing; a
// decision that finds nothing held makes the run a copy of the one without it, which is skipped.

import (
	"context"
	"fmt"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cfs "kaze-sync/internal/client/fs"
)

// mcStep is one step of a script: dev is -1 for 't'.
type mcStep struct {
	dev int
	act byte
}

type mcScript []mcStep

func (sc mcScript) String() string {
	var b strings.Builder
	for i, st := range sc {
		if i > 0 {
			b.WriteByte(' ')
		}
		if st.dev < 0 {
			b.WriteByte('t')
			continue
		}
		fmt.Fprintf(&b, "%c%d", st.act, st.dev)
	}
	return b.String()
}

func mcLocal(act byte) bool { return strings.IndexByte(mcLocalOrder, act) >= 0 }

// mcLocalOrder is the fixed order of the local steps between two network steps of a device.
const mcLocalOrder = "raby"

// mcDevSeqs lists the step sequences of one device of at most n steps over alpha, in canonical form (see above).
func mcDevSeqs(n int, alpha string) []string {
	var out []string
	var walk func(seq []byte)
	walk = func(seq []byte) {
		out = append(out, string(seq))
		if len(seq) == n {
			return
		}
		for i := 0; i < len(alpha); i++ {
			next := append(seq[:len(seq):len(seq)], alpha[i])
			if mcCanonDev(next) {
				walk(next)
			}
		}
	}
	walk(nil)
	return out
}

// mcCanonDev checks the last step of a device sequence against the canonical form.
func mcCanonDev(seq []byte) bool {
	last := seq[len(seq)-1]
	net, synced := false, false
	for _, c := range seq[:len(seq)-1] {
		net = net || !mcLocal(c)
		synced = synced || c == 's'
	}
	switch {
	case last == 'r' && !net, (last == 'u' || last == 'd') && !synced:
		return false
	case !mcLocal(last):
		return true
	}
	for i := len(seq) - 2; i >= 0 && mcLocal(seq[i]); i-- { // the run of local steps it joins
		if strings.IndexByte(mcLocalOrder, seq[i]) >= strings.IndexByte(mcLocalOrder, last) {
			return false
		}
	}
	return true
}

// mcInterleave calls fn with every canonical interleaving of x (device 0) and y (device 1).
func mcInterleave(x, y string, fn func(mcScript)) {
	seq := make(mcScript, 0, len(x)+len(y))
	var rec func(i, j int)
	rec = func(i, j int) {
		if n := len(seq); n >= 2 {
			p, q := seq[n-2], seq[n-1]
			if p.dev != q.dev && mcLocal(q.act) && (!mcLocal(p.act) || q.dev < p.dev) {
				return
			}
		}
		if i == len(x) && j == len(y) {
			fn(seq)
			return
		}
		if i < len(x) {
			seq = append(seq, mcStep{0, x[i]})
			rec(i+1, j)
			seq = seq[:len(seq)-1]
		}
		if j < len(y) {
			seq = append(seq, mcStep{1, y[j]})
			rec(i, j+1)
			seq = seq[:len(seq)-1]
		}
	}
	rec(0, 0)
}

// mcTicks calls fn with sc and a 't' at each place where it can matter: after a network step and right before
// another (before the first one the folder has no write a window could hold, and a local step commutes with it).
func mcTicks(sc mcScript, fn func(mcScript)) {
	net := false
	for k := 1; k < len(sc); k++ {
		net = net || !mcLocal(sc[k-1].act)
		if !net || mcLocal(sc[k].act) {
			continue
		}
		with := make(mcScript, 0, len(sc)+1)
		fn(append(append(append(with, sc[:k]...), mcStep{-1, 't'}), sc[k:]...))
	}
}

// mcEnv is one server with two enrolled devices, used by one worker for many runs, each in a new folder.
type mcEnv struct {
	t      *testing.T
	e      *cenv
	h      http.Handler
	devs   []Device
	apis   []*API
	cur    atomic.Pointer[sim]
	base   time.Time
	dir    string
	fid    int64 // the folder of every run, emptied before each
	runs   int
	window int64 // the write_window last set
	stats  mcStats
}

type mcStats struct {
	runs, skipped, crashes, refused, overReported int
}

func newMCEnv(t *testing.T) *mcEnv {
	m := &mcEnv{t: t, base: time.Now().Truncate(time.Hour), dir: t.TempDir()}
	m.e = newCEnvAt(t, func() time.Time {
		if s := m.cur.Load(); s != nil {
			return s.srvNow()
		}
		return m.base
	})
	m.h = m.e.srv.Handler()
	m.fid = m.e.newFolder("mc")
	for ci := 0; ci < 2; ci++ {
		dev, api := m.e.newDevice()
		m.devs, m.apis = append(m.devs, dev), append(m.apis, api)
		m.e.mapFolder(dev, m.fid, "/mc/"+strconv.Itoa(ci), true)
	}
	return m
}

// empty removes every file and version of the folder, so that a run starts as in a new folder (only the seqs go on
// from the last run's, and the blob store keeps its blocks; run writes contents no run before had): creating a
// folder costs as much as a short run.
func (m *mcEnv) empty() {
	db := m.e.folderDB(m.fid)
	defer db.Close()
	if _, err := db.Exec(`DELETE FROM files; DELETE FROM versions`); err != nil {
		m.t.Fatal(err)
	}
}

// mcRun is the outcome of one run.
type mcRun struct {
	calls   int  // HTTP requests of the script's steps
	skipped bool // a step changed nothing: the run is a copy of a shorter one
}

// run plays a script in a new folder, then settles and checks; crashAt (1-based, 0 for none) crashes at that HTTP
// request of the script, after the server handled it when after is set.
func (m *mcEnv) run(sc mcScript, window int64, crashAt int, after bool) (out mcRun) {
	t, e := m.t, m.e
	m.runs++
	m.base = m.base.Add(time.Hour) // every run on a later clock: the server never sees its time go back
	s := &sim{t: t, e: e, rng: rand.New(rand.NewSource(1)), crash: &crasher{}, now: m.base, keep: map[string]bool{}, where: map[string]string{},
		rules: map[int64][]simRule{}, cfgVer: map[int64]int{}, hist: map[int64][]acc{}, maxSeq: map[int64]int64{}, edit: map[string]int64{},
		waived: map[string]bool{}, window: window, closeOwn: true, stable: mcStable}
	m.cur.Store(s)
	defer m.cur.Store(nil)
	if m.runs == 1 || window != m.window {
		s.setWindow(window)
		m.window = window
	}
	m.empty()
	fid := m.fid
	s.rules[fid], s.cfgVer[fid] = []simRule{{Mode: "single"}}, 1
	hc := &crasher{at: crashAt, after: after}
	runDir := filepath.Join(m.dir, strconv.Itoa(m.runs))
	for ci, dev := range m.devs {
		s.devIDs = append(s.devIDs, dev.DeviceID)
		api := &API{Base: m.apis[ci].Base, Token: m.apis[ci].Token, HC: &http.Client{Transport: simTransport{h: m.h, c: hc, s: s, who: dev.Name}}}
		c := &simClient{name: dev.Name, idx: ci, devID: dev.DeviceID, api: api}
		c.folders = []*simFolder{{id: fid, dbPath: filepath.Join(runDir, strconv.Itoa(ci)+".db"),
			mem: cfs.NewMem(cfs.MemOptions{Clock: 1_000_000_000_000 + int64(ci)*1_000_000_000})}}
		s.clients = append(s.clients, c)
	}
	os.MkdirAll(runDir, 0o755)
	defer func() {
		for _, c := range s.clients {
			c.folders[0].f.DB.Close()
		}
		os.RemoveAll(runDir)
	}()
	defer func() {
		if t.Failed() {
			t.Logf("script %q, write_window %d, crash at request %d (after %v)", sc, window, crashAt, after)
		}
	}()
	for _, c := range s.clients {
		s.open(c, c.folders[0])
	}
	edits := [2]int{}
	for _, st := range sc {
		s.now = s.now.Add(time.Second)
		if st.dev < 0 {
			s.now = s.now.Add(time.Duration(window+60) * time.Second)
			continue
		}
		c := s.clients[st.dev]
		sf := c.folders[0]
		switch st.act {
		case 'a', 'b', 'y':
			edits[st.dev]++
			p := string(st.act) + ".txt"
			if st.act == 'y' {
				p = "b.txt"
			}
			// The run number makes every content new to the blob store, which empty leaves: else a replay finds the
			// blocks of the runs before, sends no upload, and the crash sweep never reaches the upload request.
			mcWrite(sf.mem, p, fmt.Sprintf("run %d dev%d write %d", m.runs, st.dev, edits[st.dev]))
			if st.act == 'y' { // modified now: the scans leave it until it is mcStable old
				sf.mem.SetMeta(p, s.now.UnixNano(), false)
			}
			s.observe(c, sf, true)
		case 's':
			s.sync(c, sf)
			s.observe(c, sf, false)
		case 'r':
			s.open(c, sf)
		case 'u', 'd':
			if len(sf.heldList()) == 0 {
				m.stats.skipped++
				return mcRun{skipped: true}
			}
			s.decideFirst(c, sf, st.act == 'u')
			s.observe(c, sf, false)
		}
	}
	out.calls = hc.n
	if crashAt > 0 {
		if hc.at != 0 { // the script made fewer requests: no crash, a copy of the run without it
			m.stats.skipped++
			return mcRun{calls: hc.n, skipped: true}
		}
		m.stats.crashes++
	}
	hc.at = 0
	s.settle()
	m.stats.runs++
	m.stats.overReported += s.overReported
	return out
}

// decideFirst carries out the user's decision on the first held change: upload it, or discard it keeping the local
// copy in .syncsaved.
func (s *sim) decideFirst(c *simClient, sf *simFolder, upload bool) {
	defer func() { // a crash in the middle of carrying a decision out: the process starts again
		if r := recover(); r != nil {
			if _, ok := r.(simCrash); !ok {
				panic(r)
			}
			s.crashes++
			s.open(c, sf)
		}
	}()
	h := sf.heldList()[0]
	action := ActDiscard
	if upload {
		action = ActUpload
	}
	if sf.resolve(context.Background(), h.Path, action, true) == nil {
		s.decided++
	}
}

func mcWrite(m *cfs.Mem, p, data string) {
	m.Remove(p)
	w, _, err := m.OpenAppend(p)
	if err != nil {
		return
	}
	w.Write([]byte(data))
	w.Close()
}

// mcBound reads the bound of the search: MC_STEPS steps per device (default 1), MC_CRASH=0 to leave out the crash
// runs.
func mcBound() (steps int, crash bool) {
	steps, crash = 1, true
	if v, err := strconv.Atoi(os.Getenv("MC_STEPS")); err == nil {
		steps = v
	}
	return steps, os.Getenv("MC_CRASH") != "0"
}

// mcShard reads MC_SHARD=i/n (0 <= i < n): this process takes every n-th script from the i-th on.
func mcShard() (i, n int, ok bool) {
	a, b, found := strings.Cut(os.Getenv("MC_SHARD"), "/")
	i, err1 := strconv.Atoi(a)
	n, err2 := strconv.Atoi(b)
	return i, n, found && err1 == nil && err2 == nil && n > 0 && i >= 0 && i < n
}

const mcAlpha = "abysud" + "r"

// mcStable is Folder.Stable: the other writes have mtimes long past, a 'y' write stays unsent for this long, through
// the rest of the script (a 't' is shorter), until settle passes it.
const mcStable = time.Hour

// mcWorkers runs that many at once: more only wait on each other (the SQLite engine allocates under one lock in the
// process; 4 workers did 3739 runs in 9.7 s, 32 took 18 s and five times the CPU). MC_SHARD=i/n splits a deep run
// over n processes.
const mcWorkers = 4

// Over 100 ms: every script of the bound runs against the real engine and server (see the file comment). The default
// is 1 step per device; MC_STEPS=2 and 3 are the deep runs of docs/agents/deep-tests.md. 4 steps per device, about 15 million
// scripts before the crash runs, is out of reach on the real code.
func TestModelCheckSingleWriter(t *testing.T) {
	oneWorker(t)
	steps, crash := mcBound()
	seqs := mcDevSeqs(steps, mcAlpha)
	type job struct {
		sc     mcScript
		window int64
	}
	var jobs, later []job // later: write_window 600, after all of 0, so that a worker seldom sets it
	for _, x := range seqs {
		for _, y := range seqs {
			mcInterleave(x, y, func(sc mcScript) {
				plain := append(mcScript(nil), sc...)
				jobs = append(jobs, job{plain, 0})
				later = append(later, job{plain, 600})
				mcTicks(plain, func(with mcScript) { later = append(later, job{with, 600}) })
			})
		}
	}
	jobs = append(jobs, later...)
	if i, n, ok := mcShard(); ok {
		var mine []job
		for k := i; k < len(jobs); k += n {
			mine = append(mine, jobs[k])
		}
		jobs = mine
	}
	workers := min(mcWorkers, runtime.GOMAXPROCS(0))
	var mu sync.Mutex
	var total mcStats
	var next atomic.Int64
	t.Run("w", func(t *testing.T) {
		for w := 0; w < workers; w++ {
			t.Run(strconv.Itoa(w), func(t *testing.T) {
				t.Parallel()
				m := newMCEnv(t)
				for {
					i := int(next.Add(1)) - 1
					if i >= len(jobs) || t.Failed() {
						break
					}
					j := jobs[i]
					r := m.run(j.sc, j.window, 0, false)
					if r.skipped || !crash {
						continue
					}
					for k := 1; k <= r.calls; k++ {
						m.run(j.sc, j.window, k, false)
						m.run(j.sc, j.window, k, true)
					}
				}
				mu.Lock()
				total.runs += m.stats.runs
				total.skipped += m.stats.skipped
				total.crashes += m.stats.crashes
				total.overReported += m.stats.overReported
				mu.Unlock()
			})
		}
	})
	t.Logf("%d scripts of up to %d steps per device; %d runs (%d with a crash), %d skipped as copies; %d refusals only a since smaller than needed caused",
		len(jobs), steps, total.runs, total.crashes, total.skipped, total.overReported)
}
