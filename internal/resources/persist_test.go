package resources

import (
	"testing"
	"time"
)

func TestMarshalRestoreContinuesCoverage(t *testing.T) {
	start := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	a := New()
	for i := 0; i <= 10; i++ {
		a.Observe(start.Add(time.Duration(i)*time.Minute), Reading{RSS: 30_000_000 + uint64(i)*1_000_000, CPU: float64(i)})
	}
	a.BeginGC(start.Add(10*time.Minute), Reading{RSS: 40_000_000, CPU: 10, HWM: 50_000_000}, 64<<20)
	a.EndGC(start.Add(11*time.Minute), Reading{RSS: 40_000_000, CPU: 11, HWM: 50_000_000}, 5, true)
	want := a.Days(start.Add(11 * time.Minute))[0]
	b, err := a.Marshal()
	if err != nil {
		t.Fatal(err)
	}

	r := New()
	if err = r.Restore(b); err != nil {
		t.Fatal(err)
	}
	got := r.Days(start.Add(11 * time.Minute))[0]
	if got.Samples != want.Samples || *got.RSSMedianMB != *want.RSSMedianMB || got.CoverageSeconds != want.CoverageSeconds || len(got.GCCycles) != 1 || got.GCCycles[0].BlockRefs == nil || *got.GCCycles[0].BlockRefs != 5 {
		t.Fatalf("restored %+v want %+v", got, want)
	}
	// The ten minutes the process was down are not coverage; time after it adds up.
	r.Observe(start.Add(21*time.Minute), Reading{RSS: 30_000_000, CPU: 1})
	r.Observe(start.Add(22*time.Minute), Reading{RSS: 30_000_000, CPU: 2})
	if d := r.Days(start.Add(22 * time.Minute))[0]; d.CoverageSeconds != want.CoverageSeconds+60 || d.Samples != want.Samples+2 {
		t.Fatalf("after restart %+v", d)
	}
}

func TestRestoreRejectsBadData(t *testing.T) {
	for _, in := range []string{`not json`, `[{"date":"2026-12-09"}]`, `[{"date":"2026-12-09","start":"2026-12-09T00:00:00Z","end":"2026-12-10T00:00:00Z","rss":{"999":1}}]`} {
		if err := New().Restore([]byte(in)); err == nil {
			t.Fatalf("accepted %s", in)
		}
	}
}
