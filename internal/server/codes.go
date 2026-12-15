package server

import (
	"net/http"
	"sort"
	"strings"
	"time"
)

// The pending enrollment codes (design 2.5 "待注册项"). A code lives only in s.codes (memory, a hash and the name); one
// name has at most one. This table is the whole life of a name's code once it exists: cancel and enroll go through codeNext; adding and expiry are done by the callers (web.go addDevice, codeStateLocked).
type codeState int

const (
	codeNone    codeState = iota // no code for the name (never added, cancelled, expired or used)
	codeWaiting                  // a code was shown and has not been used or expired
)

type codeEvent int

const (
	evAdd    codeEvent = iota // the administrator adds the device
	evCancel                  // the administrator cancels the pending entry
	evExpire                  // codeLife has passed
	evEnroll                  // a device presents the code
)

var codeTable = map[codeState]map[codeEvent]codeState{
	codeNone:    {evAdd: codeWaiting},
	codeWaiting: {evCancel: codeNone, evExpire: codeNone, evEnroll: codeNone},
}

func codeNext(st codeState, ev codeEvent) (codeState, bool) {
	next, ok := codeTable[st][ev]
	return next, ok
}

// purgeExpiredLocked drops the codes that have expired (evExpire). The caller holds s.mu.
func (s *Server) purgeExpiredLocked() {
	for k, c := range s.codes {
		if s.now().After(c.expires) {
			delete(s.codes, k)
		}
	}
}

// codeStateLocked returns the state of name's code and the code itself, after dropping the expired ones. The caller holds s.mu.
func (s *Server) codeStateLocked(name string) (codeState, pendingCode) {
	s.purgeExpiredLocked()
	for _, c := range s.codes {
		if c.name == name {
			return codeWaiting, c
		}
	}
	return codeNone, pendingCode{}
}

// pendingRow is one line of the overview's "待注册" rows.
type pendingRow struct {
	Name    string
	Expires int64
}

// pendingRows lists the unused codes by name.
func (s *Server) pendingRows() []pendingRow {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.purgeExpiredLocked()
	var rows []pendingRow
	for _, c := range s.codes {
		rows = append(rows, pendingRow{c.name, c.expires.Unix()})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	return rows
}

// cancelPending withdraws the unused code of a device name (the "取消" button of the overview, and the admin tool's
// device-cancel). A name that has no code any more (used, expired, cancelled) has no cancel transition: 404.
func (s *Server) cancelPending(w http.ResponseWriter, r *http.Request) error {
	name := strings.TrimSpace(r.FormValue("name"))
	s.mu.Lock()
	st, _ := s.codeStateLocked(name)
	if _, ok := codeNext(st, evCancel); !ok {
		s.mu.Unlock()
		return bad(http.StatusNotFound, "/", "err.pendingGone")
	}
	for k, c := range s.codes {
		if c.name == name {
			delete(s.codes, k)
		}
	}
	s.bumpLocked()
	s.mu.Unlock()
	http.Redirect(w, r, "/", http.StatusSeeOther)
	return nil
}

// minutesLeft is the time to expiry in whole minutes, rounded up, at least 1.
func minutesLeft(now, expires time.Time) int {
	return max(1, int((expires.Sub(now)+time.Minute-1)/time.Minute))
}
