package webhooks

import (
	"testing"
	"time"
)

// FuzzCursor: a decoded cursor round-trips, and anything else is refused
// without panicking.
func FuzzCursor(f *testing.F) {
	f.Add(encodeCursor(&Message{ID: "msg_abc", CreatedAt: time.Unix(1_700_000_000, 5)}))
	f.Add("")
	f.Add("bXNnXw")
	f.Fuzz(func(t *testing.T, c string) {
		at, id, err := decodeCursor(c)
		if err != nil {
			return
		}
		again := encodeCursor(&Message{ID: id, CreatedAt: at})
		if at2, id2, err := decodeCursor(again); err != nil || !at2.Equal(at) || id2 != id {
			t.Fatalf("%q does not round-trip", c)
		}
	})
}
