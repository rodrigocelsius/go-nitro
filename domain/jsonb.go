package domain

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
)

// JSONSlice is a []T persisted as JSON (driver.Valuer / sql.Scanner).
// encoding/json treats it like a normal slice. SQL column type depends on dialect
// (Postgres JSONB, MySQL JSON, SQLite TEXT, SQL Server NVARCHAR).
//
//	Missions nitro.JSONSlice[string] `db:"missions"`
//	// or: nitro.StringSlice
type JSONSlice[T any] []T

// Value implements driver.Valuer. It returns the JSON text as a string, not []byte:
// with pgx in simple protocol mode (pgbouncer=true) a []byte parameter is sent as a
// bytea literal ('\x5b…'), which Postgres rejects as json/jsonb input.
func (s JSONSlice[T]) Value() (driver.Value, error) {
	if s == nil {
		return "[]", nil
	}
	return jsonText([]T(s))
}

// jsonText marshals v and returns the JSON as a string driver value (see JSONSlice.Value).
func jsonText(v any) (driver.Value, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

// Scan implements sql.Scanner.
func (s *JSONSlice[T]) Scan(value any) error {
	if s == nil {
		return errors.New("jsonb: Scan on nil *JSONSlice")
	}
	b, err := jsonbBytes(value, true)
	if err != nil {
		return err
	}
	var out []T
	if err := json.Unmarshal(b, &out); err != nil {
		return err
	}
	*s = JSONSlice[T](out)
	return nil
}

// StringSlice is JSONB []string.
type StringSlice = JSONSlice[string]

// JSON wraps any value as a JSON column (objects, maps, nested structs).
// Prefer JSONSlice for arrays when you want []T field semantics.
//
//	Meta nitro.JSON[map[string]any] `db:"meta"`
type JSON[T any] struct {
	V T `json:"-"`
}

// MarshalJSON serializes the inner value (not a {"V":…} wrapper).
func (j JSON[T]) MarshalJSON() ([]byte, error) {
	return json.Marshal(j.V)
}

// UnmarshalJSON populates the inner value.
func (j *JSON[T]) UnmarshalJSON(data []byte) error {
	return json.Unmarshal(data, &j.V)
}

// Value implements driver.Valuer (JSON text as a string; see JSONSlice.Value).
func (j JSON[T]) Value() (driver.Value, error) {
	return jsonText(j.V)
}

// Scan implements sql.Scanner.
func (j *JSON[T]) Scan(value any) error {
	if j == nil {
		return errors.New("jsonb: Scan on nil *JSON")
	}
	b, err := jsonbBytes(value, false)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, &j.V)
}

func jsonbBytes(value any, emptyArray bool) ([]byte, error) {
	if value == nil {
		if emptyArray {
			return []byte("[]"), nil
		}
		return []byte("null"), nil
	}
	switch v := value.(type) {
	case []byte:
		if len(v) == 0 {
			if emptyArray {
				return []byte("[]"), nil
			}
			return []byte("null"), nil
		}
		return v, nil
	case string:
		if v == "" {
			if emptyArray {
				return []byte("[]"), nil
			}
			return []byte("null"), nil
		}
		return []byte(v), nil
	case []any, map[string]any:
		return json.Marshal(v)
	default:
		// pgx / drivers may already decode JSON into Go values.
		if b, err := json.Marshal(v); err == nil {
			return b, nil
		}
		return nil, fmt.Errorf("jsonb: unsupported Scan type %T", value)
	}
}
