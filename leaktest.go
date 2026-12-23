package nitro

import (
	"runtime"
	"testing"
	"time"
)

// CheckLeaks registers a goroutine leak check at the end of the test.
// If the goroutine count increases after the test, the test fails. settle
// (default 100ms) is how long goroutines get to finish.
//
// Usage:
//
//	func TestMyFeature(t *testing.T) {
//	    nitro.CheckLeaks(t)
//	    // ... code that must not leak goroutines
//	}
func CheckLeaks(t *testing.T, settle ...time.Duration) {
	t.Helper()
	wait := 100 * time.Millisecond
	if len(settle) > 0 {
		wait = settle[0]
	}
	before := runtime.NumGoroutine()

	t.Cleanup(func() {
		time.Sleep(wait)
		after := runtime.NumGoroutine()
		if after > before {
			t.Errorf("goroutine leak detected: before=%d, after=%d (leaked %d)",
				before, after, after-before)
		}
	})
}
