package server

import (
	"testing"
)

// refresh() in web/app.js numbers its requests: an older response must not overwrite a newer one.
func TestRefreshSeqScript(t *testing.T) {
	t.Parallel()
	runJSTest(t, "refreshseq.test.js")
}
