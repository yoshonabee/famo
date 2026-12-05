package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"famo/internal/diagnostics"
)

func boundCall(fn func()) (err error) {
	defer recoverBound(&err)
	fn()
	return nil
}

func TestRecoverBoundReturnsErrorAndLogsLocally(t *testing.T) {
	dir := t.TempDir()
	m, _ := diagnostics.New(diagnostics.Options{Dir: dir})
	boundReporter.Store(m)
	defer boundReporter.Store(nil)
	if err := boundCall(func() { panic("bound method failed") }); err != errBoundPanic {
		t.Fatalf("err = %v", err)
	}
	if err := boundCall(func() {}); err != nil {
		t.Fatalf("no panic returned %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "crash.log"))
	if !strings.Contains(string(data), "bound method failed") {
		t.Fatalf("log %q", data)
	}
	func() { defer recoverBound(nil); panic("void method") }() // must not propagate
}
