package pgx

import "encoding/hex"

// normalizeValues converts driver values that do not survive the trip through
// map[string]any: pgx returns a uuid column as [16]byte, which scanned into a string
// field became "[1 162 …]" and encoded to JSON as an array of numbers. It becomes the
// canonical text form, as database/sql drivers return it.
func normalizeValues(values []any) []any {
	for i, v := range values {
		if u, ok := v.([16]byte); ok {
			values[i] = uuidString(u)
		}
	}
	return values
}

func uuidString(u [16]byte) string {
	var b [36]byte
	hex.Encode(b[0:8], u[0:4])
	b[8] = '-'
	hex.Encode(b[9:13], u[4:6])
	b[13] = '-'
	hex.Encode(b[14:18], u[6:8])
	b[18] = '-'
	hex.Encode(b[19:23], u[8:10])
	b[23] = '-'
	hex.Encode(b[24:], u[10:16])
	return string(b[:])
}
