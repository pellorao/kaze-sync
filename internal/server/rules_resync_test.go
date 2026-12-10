package server

import (
	"net/url"
	"regexp"
	"testing"

	"kaze-sync/internal/proto"
)

var resyncAttr = regexp.MustCompile(`data-resync="(\d+)"`)

// saveRulesConfirmed saves rule text the way a person does: the first post lists the hits, the second carries the token.
func (e *env) saveRulesConfirmed(path, text string) {
	e.t.Helper()
	c := e.webClient()
	e.login(c, "pw")
	st, body := e.post(c, path, url.Values{"rules": {text}})
	if st == 303 {
		return
	}
	m := confirmToken.FindStringSubmatch(body)
	if st != 409 || m == nil {
		e.t.Fatalf("save %q: %d\n%s", text, st, body)
	}
	if st, _ = e.post(c, path, url.Values{"rules": {text}, "confirm": {m[1]}}); st != 303 {
		e.t.Fatalf("confirmed save %q: %d", text, st)
	}
}

// previewResync asks the preview of a rule text and returns the hit count and the resync count it reports.
func (e *env) previewResync(path, text string) (hits, resync string) {
	e.t.Helper()
	c := e.webClient()
	e.login(c, "pw")
	st, body := e.post(c, path, url.Values{"rules": {text}})
	h, r := regexp.MustCompile(`data-hits="(\d+)"`).FindStringSubmatch(body), resyncAttr.FindStringSubmatch(body)
	if st != 200 || h == nil || r == nil {
		e.t.Fatalf("preview %q: %d, hits %v resync %v\n%s", text, st, h, r, body)
	}
	return h[1], r[1]
}

// Taking a rule away deletes nothing from the server; the preview says how many files the exclusion had deleted that no
// rule covers any more, which the devices that kept their copies upload again (design 8.3).
func TestPreviewOfRemovedRulesCountsFilesThatSyncAgain(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.setAdminPassword("pw")
	f := e.folder("F")
	e.commit(f, e.op("old.txt", 0, "o"))
	e.commit(f, proto.Op{Path: "old.txt", BaseSeq: e.seq(f)}) // an ordinary deletion: no rule is behind it
	e.commit(f, e.op("build/a.o", 0, "a"), e.op("build/b.o", 0, "b"), e.op("keep.txt", 0, "k"))
	e.saveRulesConfirmed("/folders/"+itoa(f)+"/rules", "build/")

	for _, c := range []struct{ text, hits, resync string }{
		{"build/", "0", "0"},                // unchanged rules free nothing
		{"", "0", "2"},                      // both build files come back
		{"build/a.o", "0", "1"},             // one of them stays excluded
		{"build/\nkeep.txt", "1", "0"},      // adding a rule frees nothing and deletes keep.txt
		{"build/b.o\nkeep.txt", "1", "1"},   // a swap does both
		{"build/*.o\n!build/a.o", "0", "1"}, // a later exception frees one: the same judge as the save
	} {
		if h, r := e.previewResync("/folders/"+itoa(f)+"/rules/preview", c.text); h != c.hits || r != c.resync {
			t.Errorf("rules %q: hits %s resync %s, want %s and %s", c.text, h, r, c.hits, c.resync)
		}
	}

	// The preview stored nothing; the save of the removal deletes no file and the next preview has nothing to free.
	if e.fcount(f, `SELECT count(*) FROM files WHERE hash IS NOT NULL`) != 1 {
		t.Fatal("a preview changed the files")
	}
	e.saveRulesConfirmed("/folders/"+itoa(f)+"/rules", "")
	if e.fcount(f, `SELECT count(*) FROM files WHERE hash IS NOT NULL`) != 1 {
		t.Fatal("removing the rule changed the files on the server")
	}
}

// The global rules reach every folder, and a folder's own rules still hold after a global one is removed.
func TestPreviewOfRemovedGlobalRulesCountsEveryFolder(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.setAdminPassword("pw")
	f1, f2 := e.folder("One"), e.folder("Two")
	e.commit(f1, e.op("x.log", 0, "1"), e.op("y.tmp", 0, "1"))
	e.commit(f2, e.op("z.log", 0, "2"))
	e.setFolderRules(f1, "*.tmp")
	e.saveRulesConfirmed("/rules", "*.log\n*.tmp")

	if h, r := e.previewResync("/rules/preview", ""); h != "0" || r != "2" { // x.log and z.log; y.tmp is still the folder's own
		t.Errorf("hits %s resync %s", h, r)
	}
	if h, r := e.previewResync("/rules/preview", "*.log"); h != "0" || r != "0" { // nothing freed: x.log and z.log are still covered
		t.Errorf("hits %s resync %s", h, r)
	}
}
