package server

import (
	"bytes"
	"net/url"
	"strings"
	"testing"
	"time"
)

// restoreExcludedEnv is a folder with a.log and docs/b.log (each with an old version), docs/c.txt (also changed) and
// the time before the changes. The rules are set by the tests after the files are in, as a rule saved later would be.
func restoreExcludedEnv(t *testing.T) (e *env, f int64, at string) {
	e = newEnv(t)
	e.setAdminPassword("pw")
	e.login(e.webClient(), "pw")
	f = e.folder("Docs")
	e.commit(f, e.op("a.log", 0, "a1"), e.op("docs/b.log", 0, "b1"), e.op("docs/c.txt", 0, "c1"))
	e.clk.Add(time.Hour)
	at = e.clk.Now().Format("2006-01-02 15:04:05")
	e.clk.Add(time.Hour)
	e.commit(f, e.op("a.log", 1, "a2"), e.op("docs/b.log", 2, "b2"), e.op("docs/c.txt", 3, "c2"))
	return e, f, at
}

func (e *env) setFolderRules(f int64, rules string) {
	e.t.Helper()
	if _, err := e.s.db.Exec(`UPDATE folders SET rules=? WHERE id=?`, rules, f); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) versionID(f int64, path string) string {
	db, _ := e.s.folderDB(f)
	var id int64
	db.QueryRow(`SELECT id FROM versions WHERE path=? ORDER BY id LIMIT 1`, path).Scan(&id)
	return itoa(id)
}

// One file whose path the rules cover is not restored, by any of the three ways, and the page says to change the rules
// first; once the rule is gone the same request restores it (design 4.5 "恢复与排除规则").
func TestRestoringAnExcludedFileIsRefused(t *testing.T) {
	t.Parallel()
	e, f, at := restoreExcludedEnv(t)
	c := e.webClient()
	e.login(c, "pw")
	base := "/folders/" + itoa(f)
	e.setFolderRules(f, "*.log")
	before := e.fcount(f, `SELECT count(*) FROM versions`)

	for name, form := range map[string]struct {
		path string
		form url.Values
	}{
		"version":              {"/restore", url.Values{"version": {e.versionID(f, "a.log")}}},
		"last content":         {"/restore", url.Values{"path": {"a.log"}}},
		"point in time (file)": {"/restore-dir", url.Values{"path": {"a.log"}, "time": {at}}},
	} {
		st, body := e.post(c, base+form.path, form.form)
		if st != 409 || !strings.Contains(body, "这个文件被排除规则排除, 先改规则再恢复") {
			t.Errorf("%s: %d\n%s", name, st, body)
		}
	}
	if e.fcount(f, `SELECT count(*) FROM versions`) != before || e.fcount(f, `SELECT count(*) FROM files WHERE path='a.log' AND device='web'`) != 0 {
		t.Fatal("a refused restore changed something")
	}

	// A global rule counts the same.
	e.setFolderRules(f, "")
	if _, err := e.s.db.Exec(`UPDATE meta SET value='*.log' WHERE key='global_rules'`); err != nil {
		t.Fatal(err)
	}
	if st, _ := e.post(c, base+"/restore", url.Values{"path": {"a.log"}}); st != 409 {
		t.Errorf("global rule: %d", st)
	}

	// The rule is changed: the same request goes through.
	if _, err := e.s.db.Exec(`UPDATE meta SET value='' WHERE key='global_rules'`); err != nil {
		t.Fatal(err)
	}
	if st, _ := e.post(c, base+"/restore", url.Values{"version": {e.versionID(f, "a.log")}}); st != 303 {
		t.Errorf("after the rule is gone: %d", st)
	}
	if st, _ := e.post(c, base+"/restore-dir", url.Values{"path": {"docs/b.log"}, "time": {at}}); st != 303 {
		t.Errorf("point in time after the rule is gone: %d", st)
	}
}

// A directory restore skips the covered files one by one, restores the rest and says which it skipped; the preview
// does not count them as files it would restore.
func TestDirRestoreSkipsExcludedFiles(t *testing.T) {
	t.Parallel()
	e, f, at := restoreExcludedEnv(t)
	c := e.webClient()
	e.login(c, "pw")
	base := "/folders/" + itoa(f)
	e.setFolderRules(f, "*.log")

	_, pv := e.get(c, base+"/restore-preview?"+url.Values{"path": {""}, "time": {at}}.Encode())
	if !strings.Contains(pv, `data-count="1"`) || !strings.Contains(pv, "docs/c.txt") || strings.Contains(pv, "b.log") || !strings.Contains(pv, "2 个被排除规则排除, 将跳过") {
		t.Errorf("preview:\n%s", pv)
	}

	resp, err := c.PostForm(e.ts.URL+base+"/restore-dir", url.Values{"path": {""}, "time": {at}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	loc, _ := url.Parse(resp.Header.Get("Location"))
	q := loc.Query()
	if resp.StatusCode != 303 || q.Get("restored") != "1" || q.Get("failed") != "0" || q.Get("skipped") != "2" || strings.Join(q["sk"], ",") != "a.log,docs/b.log" {
		t.Fatalf("restore: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if !bytes.Equal(e.liveHash(f, "docs/c.txt"), sum("c1")) || !bytes.Equal(e.liveHash(f, "a.log"), sum("a2")) || !bytes.Equal(e.liveHash(f, "docs/b.log"), sum("b2")) {
		t.Error("the restore did not touch exactly the file that is not covered")
	}

	_, page := e.get(c, resp.Header.Get("Location"))
	if !strings.Contains(page, "已恢复 1 个文件") || !strings.Contains(page, "跳过 2 个被排除规则排除的文件") || !strings.Contains(page, "<li>a.log</li>") || !strings.Contains(page, "<li>docs/b.log</li>") {
		t.Errorf("result page:\n%s", page)
	}
	if _, page = e.get(c, base); strings.Contains(page, "被排除规则排除的文件") {
		t.Error("the skipped list stays on the page without the result parameters")
	}
}
