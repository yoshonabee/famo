package syncclient

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	minRateLimitBackoff = 5 * time.Second
	maxRateLimitBackoff = 5 * time.Minute
	maxRetryAfter       = time.Hour
)

// RateLimitError reports that the sync server answered HTTP 429. The runner
// sends no further requests until RetryAfter has elapsed.
type RateLimitError struct {
	RetryAfter time.Duration
}

// The message is stable so repeated reports are deduplicated.
func (e *RateLimitError) Error() string {
	return "sync server is rate limiting requests; sync will retry later"
}

var errResyncRequired = errors.New("sync cursor is older than the server's compaction horizon")

// retryAfter reads a Retry-After header in seconds or as an HTTP date.
func retryAfter(header string, now time.Time) (time.Duration, bool) {
	header = strings.TrimSpace(header)
	if header == "" {
		return 0, false
	}
	if seconds, err := strconv.ParseInt(header, 10, 64); err == nil {
		if seconds < 0 {
			return 0, false
		}
		return min(time.Duration(seconds)*time.Second, maxRetryAfter), true
	}
	if at, err := http.ParseTime(header); err == nil {
		return min(max(at.Sub(now), 0), maxRetryAfter), true
	}
	return 0, false
}

// rateLimited records a 429 response and returns the wait before the next
// request. Without a usable Retry-After, the wait doubles on each consecutive
// 429 from minRateLimitBackoff up to maxRateLimitBackoff.
func (r *Runner) rateLimited(header string) time.Duration {
	r.backoffMu.Lock()
	defer r.backoffMu.Unlock()
	now := time.Now()
	wait, ok := retryAfter(header, now)
	if !ok {
		wait = minRateLimitBackoff << min(r.backoffStep, 10)
		wait = min(wait, maxRateLimitBackoff)
	}
	wait = max(wait, time.Second)
	r.backoffStep++
	r.blockedUntil = now.Add(wait)
	return wait
}

func (r *Runner) clearRateLimit() {
	r.backoffMu.Lock()
	defer r.backoffMu.Unlock()
	r.backoffStep = 0
}

// rateLimitWait reports how long requests remain paused.
func (r *Runner) rateLimitWait() time.Duration {
	r.backoffMu.Lock()
	defer r.backoffMu.Unlock()
	return time.Until(r.blockedUntil)
}
