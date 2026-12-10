package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The old server of upgradePhase (upgradeFrom) has no POST /folders/{id}/writectl route, so newFreeFolder
// gets 404 there and the whole phase stops at "the old pair syncs". The phase itself needs a VM-less but heavy
// old build, so this checks the call statically.
func TestUpgradePhaseUsesOldServerRoutesOnly(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "m7.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "upgradePhase" {
			continue
		}
		found = true
		ast.Inspect(fn, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "newFreeFolder" {
				t.Errorf("upgradePhase calls newFreeFolder: the old server has no writectl route, use newFolder")
			}
			return true
		})
	}
	if !found {
		t.Fatal("upgradePhase not found")
	}
}

func TestOldFileRow(t *testing.T) {
	page := "<tr>\n<td>a.txt</td><td>18 B</td><td>2026-12-10 21:00:00</td><td>olddev</td>\n<td><a href=\"/folders/3?dir=&amp;file=a.txt\">版本</a></td>\n</tr>"
	if !oldFileRow(page, "a.txt", "18 B") {
		t.Fatal("the old page's row is not found")
	}
	if oldFileRow(page, "a.txt", "19 B") || oldFileRow(page, "b.txt", "18 B") {
		t.Fatal("a wrong size or name matches")
	}
}

// The installed server of upgradePhase predates --version (v0.2.0 added it), so the new install cannot read its version.
// versionShim stands in for the file that install runs: it answers --version and hands everything else to the real binary.
func TestVersionShim(t *testing.T) {
	dir := t.TempDir()
	real := dir + "/real"
	if err := os.WriteFile(real, []byte("#!/bin/sh\necho real \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	shim := dir + "/shim"
	if err := os.WriteFile(shim, []byte(versionShim(real, "0.0.0")), 0o755); err != nil {
		t.Fatal(err)
	}
	for args, want := range map[string]string{"--version": "kaze-syncd 0.0.0", "run --data /x": "real run --data /x"} {
		out, err := exec.Command(shim, strings.Fields(args)...).Output()
		if err != nil || strings.TrimSpace(string(out)) != want {
			t.Errorf("shim %s = %q (%v), want %q", args, out, err, want)
		}
	}
}
