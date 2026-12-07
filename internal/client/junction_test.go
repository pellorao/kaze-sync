package client

import (
	"testing"

	cfs "kaze-sync/internal/client/fs"
	"kaze-sync/internal/proto"
)

// junctionFS reports the named directory as a Windows junction: an irregular entry that is neither a directory nor
// a symbolic link, like Go's os.Lstat shows it on Windows (ModeIrregular).
type junctionFS struct {
	cfs.FS
	name string
}

func (j junctionFS) ReadDir(dir string) ([]cfs.Entry, error) {
	es, err := j.FS.ReadDir(dir)
	for i := range es {
		if dir == "" && es[i].Name == j.name {
			es[i].IsDir, es[i].IsLink, es[i].IsSymlink = false, false, true
		}
	}
	return es, err
}

// A synced directory that is replaced by a junction is skipped, and its records are not committed as deleted.
func TestJunctionReplacingDirectoryDeletesNothing(t *testing.T) {
	t.Parallel()
	e, f, g1, _, _ := pair(t)
	g1.put("dir/a", []byte("a"))
	g1.put("dir/sub/b", []byte("b"))
	g1.sync()
	if _, ok := e.serverFile(f, "dir/a"); !ok {
		t.Fatal("dir/a not on the server")
	}
	api := g1.f.API
	g1.restart(api, proto.FolderConfig{ID: f, Adopt: true}, junctionFS{g1.fs, "dir"})
	rep := g1.scan()
	if rep.Committed != 0 {
		t.Fatalf("committed %d changes under a junction", rep.Committed)
	}
	g1.sync()
	for _, p := range []string{"dir/a", "dir/sub/b"} {
		if _, ok := e.serverFile(f, p); !ok {
			t.Fatalf("%s was deleted on the server", p)
		}
	}
}

// A held change whose path was skipped by the scan (it is a junction now) stays held: the file is not gone.
func TestCleanHeldKeepsSkippedPath(t *testing.T) {
	t.Parallel()
	a, _ := singlePair(t)
	row := heldRow{Path: "d/p", Scope: "d:", Reason: "type", Kind: "add", Hash: make([]byte, 32), Size: 1, MtimeNs: 1, At: 1}
	if err := a.f.DB.putHeld([]heldRow{row}); err != nil {
		t.Fatal(err)
	}
	a.f.cleanHeld(nil, nil, nil, map[string]bool{"d/p": true})
	if rows, _ := a.f.DB.held(); len(rows) != 1 {
		t.Fatalf("a skipped path lost its held row: %d rows", len(rows))
	}
	a.f.cleanHeld(nil, nil, nil, nil)
	if rows, _ := a.f.DB.held(); len(rows) != 0 {
		t.Fatalf("a vanished path kept its held row: %d rows", len(rows))
	}
}
