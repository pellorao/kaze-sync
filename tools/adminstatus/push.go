package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// The write verbs for notification subscriptions (the bell's "delete from the list" and test push): both change
// state or reach a browser, so they are dry runs until -yes.

// postJSON posts a JSON body to a push endpoint; these answer with JSON or 204, and 401 when the session is gone.
func (a *admin) postJSON(path string, v any) (int, []byte, error) {
	body, _ := json.Marshal(v)
	req, _ := http.NewRequest("POST", a.base+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Language", "en")
	resp, err := a.c.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, b, nil
}

// pushRefusal says why a push endpoint refused: its {"error"} code.
func pushRefusal(status int, body []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error != "" {
		if status == http.StatusUnauthorized {
			return "the session is gone (login): nothing was changed; run again"
		}
		return fmt.Sprintf("status %d: %s", status, e.Error)
	}
	return fmt.Sprintf("status %d", status)
}

type pushList struct {
	Mode string `json:"mode"`
	Subs []sub  `json:"subs"`
}

func (a *admin) subscriptions() ([]sub, error) {
	b, code, err := get(a.c, a.base+"/push/subscriptions")
	if err != nil {
		return nil, err
	}
	var p pushList
	if code != 200 || json.Unmarshal(b, &p) != nil || p.Mode == "" {
		return nil, fmt.Errorf("cannot read /push/subscriptions (status %d)", code)
	}
	return p.Subs, nil
}

// subRef finds the one subscription whose id is ref.
func (a *admin) subRef(ref string) (sub, error) {
	if ref == "" {
		return sub{}, errors.New("-sub is needed (the subscription id from the notifications list)")
	}
	subs, err := a.subscriptions()
	if err != nil {
		return sub{}, err
	}
	for _, s := range subs {
		if s.ID == ref {
			return s, nil
		}
	}
	return sub{}, fmt.Errorf("no notification subscription %q (have %d)", ref, len(subs))
}

func (s sub) String() string {
	state := "ok"
	if s.Gone {
		state = "gone"
	}
	last := "never pushed"
	if s.Last != nil {
		last = fmt.Sprintf("last push status %d", s.Last.Status)
	}
	return fmt.Sprintf("%s (%s, %s, %s)", s.ID, s.Browser, state, last)
}

// pushPost is the flow both write verbs share: find the subscription, print what would happen, stop at the dry
// run, post {"id"} to the endpoint and check the success status. done is true when the verb is over (code is its
// exit code); otherwise s and the answer body go on to the verb's own reading of the result.
func (a *admin) pushPost(ref, would, endpoint string, okStatus int) (s sub, body []byte, code int, done bool, err error) {
	if s, err = a.subRef(ref); err != nil {
		return s, nil, 0, true, err
	}
	a.say(would, s)
	if !a.yes {
		a.dry()
		return s, nil, 0, true, nil
	}
	status, b, err := a.postJSON(endpoint, map[string]string{"id": s.ID})
	if err != nil {
		return s, nil, 0, true, err
	}
	if status != okStatus {
		a.say("adminstatus: the server refused it: %s", pushRefusal(status, b))
		return s, nil, 2, true, nil
	}
	return s, b, 0, false, nil
}

// pushDel removes one row of the notification list (what the web page's delete button posts).
func (a *admin) pushDel(ref string) (int, error) {
	s, _, code, done, err := a.pushPost(ref, "would delete notification subscription %s: that browser stops getting pushes until it turns them on again", "/push/unsubscribe", http.StatusNoContent)
	if done {
		return code, err
	}
	subs, err := a.subscriptions()
	if err != nil {
		return 0, err
	}
	for _, x := range subs {
		if x.ID == s.ID {
			a.say("adminstatus: the subscription is still on the list")
			return 1, nil
		}
	}
	a.say("deleted; read back: the subscription is gone from the list")
	return 0, nil
}

// pushTest sends one test push to a subscription. It reaches a browser and records the result as that
// subscription's last push, so it is a dry run until -yes.
func (a *admin) pushTest(ref string) (int, error) {
	_, b, code, done, err := a.pushPost(ref, "would send a test push to %s", "/push/test", http.StatusOK)
	if done {
		return code, err
	}
	var r struct {
		Status int    `json:"status"`
		MS     int64  `json:"ms"`
		Err    string `json:"err"`
	}
	if json.Unmarshal(b, &r) != nil {
		return 0, errors.New("/push/test answered something unreadable")
	}
	a.say("test push: push service status %d in %d ms%s", r.Status, r.MS, map[bool]string{true: ", error: " + r.Err}[r.Err != ""])
	if r.Status < 200 || r.Status > 299 {
		return 1, nil
	}
	return 0, nil
}
