package pgx

import "testing"

func TestNormalizeValues(t *testing.T) {
	u := [16]byte{0x01, 0x93, 0xa0, 0x00, 0x00, 0x00, 0x70, 0x00, 0x80, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x0a}
	got := normalizeValues([]any{u, "x", nil, []byte{1}})
	if got[0] != "0193a000-0000-7000-8000-00000000000a" {
		t.Fatalf("uuid = %v", got[0])
	}
	if got[1] != "x" || got[2] != nil {
		t.Fatalf("other values changed: %v", got)
	}
}
