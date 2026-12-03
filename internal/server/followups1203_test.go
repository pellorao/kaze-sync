package server

import (
	"net/url"
	"path/filepath"
	"testing"
	"time"
)

// A restore brings back the exec bit too: a chmod +x after the chosen time is undone.
func TestRestoreDirRestoresTheExecBit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.setAdminPassword("pw")
	c := e.webClient()
	e.login(c, "pw")
	f := e.folder("Docs")
	e.commit(f, e.op("run.sh", 0, "echo"))
	e.clk.Add(30 * time.Minute)
	t1 := e.clk.Now().Format("2006-01-02 15:04:05")
	e.clk.Add(30 * time.Minute)
	op := e.op("run.sh", 1, "echo")
	op.Exec = true
	e.commit(f, op)
	if n := e.fcount(f, `SELECT count(*) FROM files WHERE path='run.sh' AND exec=1`); n != 1 {
		t.Fatal("setup: exec bit not set")
	}
	resp, err := c.PostForm(e.ts.URL+"/folders/"+itoa(f)+"/restore-dir", url.Values{"path": {""}, "time": {t1}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if n := e.fcount(f, `SELECT count(*) FROM files WHERE path='run.sh' AND exec=0`); n != 1 {
		t.Error("the restore kept the exec bit")
	}
}

// An install refused for its flags (--san without --ca) changes nothing in the stored settings.
func TestInstallRefusedFlagsStoreNothing(t *testing.T) {
	t.Parallel()
	f := newFakeSystem(t)
	if err := f.install(InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	cert, key := writeCertPair(t, t.TempDir())
	if err := f.install(InstallOptions{Cert: cert, Key: key, SAN: "host", Listen: ":23456"}); err == nil {
		t.Fatal("--san without --ca accepted")
	}
	db, _ := OpenDB(filepath.Join(f.data, "var", "meta.db"), false)
	defer db.Close()
	if MetaString(db, "cert") != "" || MetaString(db, "listen") == ":23456" {
		t.Fatalf("a refused install stored cert=%q listen=%q", MetaString(db, "cert"), MetaString(db, "listen"))
	}
}
