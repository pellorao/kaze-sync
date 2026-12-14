package server

import (
	"testing"
)

// The filter box above the hits of a rule preview must survive a refresh (web/app.js): typing while an answer is on
// its way used to lose characters.
func TestHitsFilterScript(t *testing.T) {
	t.Parallel()
	runJSTest(t, "hitsfilter.test.js")
}
