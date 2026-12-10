package client

import (
	"os"
	"testing"
)

// walFrames runs fn and returns how many page frames the state database wrote to its WAL meanwhile: each write
// transaction costs at least one whole page, so this is what a Pull costs in disk writes (first goal: low writes).
func walFrames(t *testing.T, g *engine, fn func()) int {
	t.Helper()
	if _, err := g.f.DB.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	fn()
	st, err := os.Stat(g.dbPath + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	const header, frame = 32, 24 + 4096
	return int((st.Size() - header) / frame)
}

// A Pull that only moves the cursor, and sets the scan cursor to it, saves both in one transaction: the two values
// sit on the same page, so two transactions wrote that page twice.
func TestPullSavesCursorAndScanCursorInOneTransaction(t *testing.T) {
	t.Parallel()
	_, _, a, _, _ := pair(t)
	a.put("x.txt", []byte("one"))
	a.scan() // sends x.txt; the server's entry for it is an echo of this device's own change
	var rep Report
	n := walFrames(t, a, func() { rep = a.pull() })
	if c, s := a.f.DB.metaInt("cursor"), a.f.DB.metaInt("scanc"); c == 0 || c != s {
		t.Fatalf("setup: cursor %d, scanc %d, report %+v", c, s, rep)
	}
	if n != 1 {
		t.Fatalf("a Pull wrote %d WAL frames, want 1 (cursor and scanc in one transaction)", n)
	}
}
