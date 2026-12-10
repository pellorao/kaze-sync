package main

import (
	"go/ast"
	"go/parser"
	"go/token"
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
