package resources

import (
	"encoding/json"
	"errors"
	"time"
)

// SaveEvery is how often Run hands the retained days to Collector.Save; a crash
// loses at most this much of today's coverage, a clean stop loses none.
const SaveEvery = 10 * time.Minute

// savedDay is a retained day with the parts of daily that Day does not export.
type savedDay struct {
	Day
	RSS          map[int]uint64 `json:"rss"` // histogram bucket -> count, empty buckets left out
	ClockChanged bool           `json:"clock_changed,omitempty"`
}

// Marshal encodes the retained days (today and yesterday). The sampling state
// (last reading, running GC cycle) is not part of it: after a restore the first
// reading only starts a new interval, so the time the process was down is not
// counted as coverage.
func (c *Collector) Marshal() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	days := make([]savedDay, 0, len(c.days))
	for _, d := range c.days {
		s := savedDay{Day: d.Day, RSS: map[int]uint64{}, ClockChanged: d.clockChanged}
		for i, n := range d.rss {
			if n > 0 {
				s.RSS[i] = n
			}
		}
		days = append(days, s)
	}
	return json.Marshal(days)
}

// Restore loads what Marshal produced into an empty collector, before Start.
func (c *Collector) Restore(b []byte) error {
	var days []savedDay
	if err := json.Unmarshal(b, &days); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range days {
		if s.Date == "" || !s.Start.Before(s.End) {
			return errors.New("resources: saved day " + s.Date + " has no valid window")
		}
		d := &daily{Day: s.Day, clockChanged: s.ClockChanged}
		if d.GCCycles == nil {
			d.GCCycles = []Cycle{}
		}
		for i, n := range s.RSS {
			if i < 0 || i >= len(d.rss) {
				return errors.New("resources: saved histogram bucket out of range")
			}
			d.rss[i] = n
		}
		c.days[s.Date] = d
	}
	return nil
}

// Save passes Marshal's output to the Persist hook, if there is one.
func (c *Collector) Save() error {
	if c.Persist == nil {
		return nil
	}
	b, err := c.Marshal()
	if err != nil {
		return err
	}
	return c.Persist(b)
}
