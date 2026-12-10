package server

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"kaze-sync/internal/proto"
)

// TestRenameFolder: a rename changes only the name (the id, the folder database, the data, the history and the
// mappings stay), announces the new name in the configuration and refuses bad or taken names (design 2.3).
func TestRenameFolder(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.setAdminPassword("pw")
	c := e.webClient()
	e.login(c, "pw")
	dev, tok := e.enrollDevice("laptop", "linux")
	f := e.folder("Docs")
	e.folder("Other")
	e.mapFolder(dev, f, "/home/u/Docs")
	commit := func(path string, base int64, content string) int64 {
		t.Helper()
		st, out := e.api(tok, "commit", proto.CommitReq{Folder: f, Ops: []proto.Op{e.op(path, base, content)}})
		var resp proto.CommitResp
		if err := json.Unmarshal(out, &resp); st != 200 || err != nil || len(resp.Results) != 1 || resp.Results[0].Status != "ok" {
			t.Fatalf("commit %s: %d %s", path, st, out)
		}
		return resp.Results[0].Seq
	}
	cfgFolder := func() proto.FolderConfig {
		t.Helper()
		st, out := e.api(tok, "poll", proto.PollReq{ConfigVersion: -1})
		var resp proto.PollResp
		if err := json.Unmarshal(out, &resp); st != 200 || err != nil || resp.Config == nil || len(resp.Config.Folders) != 1 {
			t.Fatalf("poll: %d %s", st, out)
		}
		return resp.Config.Folders[0]
	}
	commit("a.txt", commit("a.txt", 0, "v1"), "v2")
	db, _ := e.s.folderDB(f)
	count := func(q string) (n int) {
		t.Helper()
		if err := db.QueryRow(q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	files, versions := count(`SELECT count(*) FROM files`), count(`SELECT count(*) FROM versions`)
	page := "/folders/" + strconv.FormatInt(f, 10)
	ver := metaInt(e.s.db, "config_version")
	for _, tc := range []struct {
		name   string
		status int
		msg    string
	}{
		{"", 400, "文件夹名称"}, {strings.Repeat("x", 65), 400, "文件夹名称"}, {"a\x01b", 400, "文件夹名称"}, {"Other", 409, "已有同名文件夹"},
	} {
		st, body := e.post(c, page+"/rename", url.Values{"name": {tc.name}})
		if st != tc.status || !strings.Contains(body, tc.msg) || !strings.Contains(body, `id="dlg-rename-folder" class="dlg" data-autoopen`) {
			t.Fatalf("rename to %q: %d", tc.name, st)
		}
	}
	if st, _ := e.post(c, page+"/rename", url.Values{"name": {" Docs "}}); st != 303 || metaInt(e.s.db, "config_version") != ver {
		t.Fatalf("same name: %d, config version %d -> %d", st, ver, metaInt(e.s.db, "config_version"))
	}
	if st, _ := e.post(c, "/folders/999/rename", url.Values{"name": {"x"}}); st != 404 {
		t.Fatalf("unknown folder: %d", st)
	}

	resp, err := c.PostForm(e.ts.URL+page+"/rename", url.Values{"name": {"123"}}) // a number is a name like any other
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 303 || resp.Header.Get("Location") != page+"?ok=saved" {
		t.Fatalf("rename: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if v := metaInt(e.s.db, "config_version"); v != ver+1 {
		t.Fatalf("config version %d, want %d", v, ver+1)
	}
	if fc := cfgFolder(); fc.ID != f || fc.Name != "123" || fc.Path != "/home/u/Docs" { // same id and mapping, new name
		t.Fatalf("config folder %+v", fc)
	}
	if count(`SELECT count(*) FROM files`) != files || count(`SELECT count(*) FROM versions`) != versions {
		t.Fatal("the folder's rows changed")
	}
	if f2, err := e.s.folderDB(f); err != nil || f2 != db {
		t.Fatalf("the folder database is another one now: %v", err)
	}
	commit("b.txt", 0, "b") // the device keeps syncing into the same folder
	if _, body := e.get(c, page); !strings.Contains(body, `value="123"`) || !strings.Contains(body, "a.txt") {
		t.Fatal("the folder page does not show the new name and the files")
	}
	if _, body := e.get(c, "/"); !strings.Contains(body, ">123<") || strings.Contains(body, ">Docs<") {
		t.Fatal("the overview does not show the new name only")
	}
	if st, _ := e.post(c, page+"/rename", url.Values{"name": {"docs"}}); st != 303 { // a name that was freed, and a case-only change
		t.Fatalf("rename back: %d", st)
	}
	if st, _ := e.post(c, page+"/rename", url.Values{"name": {"Docs"}}); st != 303 {
		t.Fatalf("case-only rename: %d", st)
	}
	if st, _ := e.post(c, "/folders/new", url.Values{"name": {"123"}}); st != 303 { // the old name 123 is free again
		t.Fatalf("new folder under the freed name: %d", st)
	}
}
