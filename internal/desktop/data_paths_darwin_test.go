//go:build darwin && !ios

package desktop

import "testing"

func TestDefaultsPathFallsBackWhenUnset(t *testing.T) {
	const fallback = "/tmp/famo-fallback.db"
	if got := DefaultsPath("FamoTestUnsetPath-7c1f", fallback); got != fallback {
		t.Fatalf("DefaultsPath() = %q, want %q", got, fallback)
	}
}
