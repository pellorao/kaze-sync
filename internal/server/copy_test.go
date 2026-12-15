package server

import "testing"

func TestCopyButtonScript(t *testing.T) {
	t.Parallel()
	runJSTest(t, "copy.test.js")
}
