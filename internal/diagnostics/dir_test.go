package diagnostics

import (
	"path/filepath"
	"testing"
)

func TestDirForIsSiblingNamedAfterDatabase(t *testing.T) {
	if got := DirFor(filepath.Join("a", "famo.db")); got != filepath.Join("a", "famo-diagnostics") {
		t.Fatal(got)
	}
	if DirFor("a/one.db") == DirFor("a/two.db") {
		t.Fatal("databases in one directory share diagnostics")
	}
}
