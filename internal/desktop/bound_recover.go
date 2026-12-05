package desktop

import (
	"errors"
	"sync/atomic"

	"famo/internal/diagnostics"
)

var boundReporter atomic.Pointer[diagnostics.Manager]

// errBoundPanic is what the web UI sees when a bound service method panics.
var errBoundPanic = errors.New("發生內部錯誤，已記錄在本機診斷紀錄")

// recoverBound is deferred at the top of every method the web UI can call
// through the Wails bridge. A panic is recorded in the local diagnostics log
// and returned to the caller as an error (when err is non-nil) instead of
// crashing the app. Methods without an error result just return zero values.
func recoverBound(err *error) {
	v := recover()
	if v == nil {
		return
	}
	diagnostics.CapturePanic(boundReporter.Load(), v)
	if err != nil {
		*err = errBoundPanic
	}
}
