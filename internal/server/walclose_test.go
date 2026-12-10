package server

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

// After Close the committed data is in meta.db and in the folder databases themselves: a backup of the main files taken
// once the service has stopped (docs/operations.md "备份与还原") must not need a -wal file, even when a request
// handler still holds a connection at that moment (http.Server.Close does not wait for handlers).
func TestCloseMergesWALIntoDatabases(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.folder("docs")
	e.commit(id, e.op("a.txt", 0, "1"), e.op("b.txt", 0, "1"))
	e.s.db.Exec(`INSERT OR REPLACE INTO meta(key, value) VALUES('probe', 'x')`)
	fdb, err := e.s.folderDB(id)
	if err != nil {
		t.Fatal(err)
	}
	for _, db := range []*sql.DB{e.s.db, fdb} {
		c, err := db.Conn(context.Background()) // a handler between two queries
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
	}
	if err := e.s.Close(); err != nil {
		t.Fatal(err)
	}
	paths := []string{filepath.Join(e.s.varDir, DBFile), FolderDBPath(e.s.varDir, id)}
	for _, p := range paths {
		if st, err := os.Stat(p + "-wal"); err == nil && st.Size() > 0 {
			t.Errorf("%s-wal still holds %d bytes after Close", filepath.Base(p), st.Size())
		}
	}
}
