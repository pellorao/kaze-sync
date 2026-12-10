package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"kaze-sync/internal/resources"
)

func newResourceServer(t *testing.T, dir string, now time.Time) *Server {
	t.Helper()
	s, err := New(dir, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	s.sessions["test-session"] = now.Add(time.Hour)
	return s
}

func serverResourceDays(t *testing.T, s *Server) []resources.Day {
	t.Helper()
	r := httptest.NewRequest("GET", "/resources", nil)
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: "test-session"})
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("GET /resources %d", w.Code)
	}
	var out resourceResponse
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.Server
}

// A restart (the process exits and a new one opens the same data directory) must
// not lose the previous day's row, and the new process keeps adding to today's.
func TestResourceDaysSurviveRestart(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.MkdirAll(dir+"/"+VarDir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := OpenDB(dir+"/"+VarDir+"/meta.db", true)
	if err != nil {
		t.Fatal(err)
	}
	if err = Migrate(db); err != nil {
		t.Fatal(err)
	}
	db.Close()

	day := time.Date(2026, 12, 8, 0, 0, 0, 0, time.Local)
	now := day.Add(36 * time.Hour)
	s := newResourceServer(t, dir, now)
	for i := 0; i <= 1440+10; i++ { // all of 12-08 plus ten minutes of 12-09
		s.resources.Observe(day.Add(time.Duration(i)*time.Minute), resources.Reading{RSS: 32_000_000, CPU: float64(i)})
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}

	s = newResourceServer(t, dir, now)
	defer s.Close()
	days := serverResourceDays(t, s)
	if len(days) != 2 || days[0].Date != "2026-12-08" || days[1].Date != "2026-12-09" {
		t.Fatalf("days after restart: %+v", days)
	}
	if d := days[0]; !d.Complete || d.CoverageSeconds != 86400 || d.Samples != 1440 || d.RSSMedianMB == nil || *d.RSSMedianMB != 32.5 {
		t.Fatalf("previous day lost or changed: %+v", d)
	}
	if d := days[1]; d.CoverageSeconds != 600 || d.Complete {
		t.Fatalf("today after restart: %+v", d)
	}
}
