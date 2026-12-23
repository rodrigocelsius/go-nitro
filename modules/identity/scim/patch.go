package scim

import (
	"encoding/json"
	"strings"
)

// PatchOp is one PATCH operation (RFC 7644 §3.5.2).
type PatchOp struct {
	Op    string          `json:"op"`
	Path  string          `json:"path"`
	Value json.RawMessage `json:"value"`
}

// boolOf reads a boolean sent as JSON or as "True"/"False" (Entra ID).
func boolOf(v json.RawMessage) (bool, error) {
	var b bool
	if json.Unmarshal(v, &b) == nil {
		return b, nil
	}
	var s string
	if json.Unmarshal(v, &s) == nil {
		switch strings.ToLower(s) {
		case "true":
			return true, nil
		case "false":
			return false, nil
		}
	}
	return false, invalid("active must be a boolean")
}

func stringOf(v json.RawMessage) (string, error) {
	var s string
	if err := json.Unmarshal(v, &s); err != nil {
		return "", invalid("a string is expected")
	}
	return s, nil
}

// emailOf reads an e-mail from a value of "emails": a list of {value,
// primary} (the primary or the first) or a plain string.
func emailOf(v json.RawMessage) string {
	var s string
	if json.Unmarshal(v, &s) == nil {
		return s
	}
	var list []struct {
		Value   string `json:"value"`
		Primary any    `json:"primary"`
	}
	if json.Unmarshal(v, &list) != nil || len(list) == 0 {
		return ""
	}
	for _, e := range list {
		if b, ok := e.Primary.(bool); ok && b || strings.EqualFold(stringAny(e.Primary), "true") {
			return e.Value
		}
	}
	return list[0].Value
}

func stringAny(v any) string { s, _ := v.(string); return s }

func setUser(u *User, path string, v json.RawMessage, remove bool) error {
	str := func(dst *string) error {
		if remove {
			*dst = ""
			return nil
		}
		s, err := stringOf(v)
		*dst = s
		return err
	}
	p := strings.ToLower(strings.TrimSpace(path))
	p = strings.TrimPrefix(p, "urn:ietf:params:scim:schemas:core:2.0:user:")
	switch {
	case p == "active":
		if remove {
			u.Active = false
			return nil
		}
		b, err := boolOf(v)
		u.Active = b
		return err
	case p == "displayname":
		return str(&u.DisplayName)
	case p == "externalid":
		return str(&u.ExternalID)
	case p == "username":
		if remove {
			return invalid("userName is required")
		}
		return str(&u.UserName)
	case p == "name.givenname":
		return str(&u.GivenName)
	case p == "name.familyname":
		return str(&u.FamilyName)
	case p == "name":
		var n struct{ GivenName, FamilyName string }
		if !remove && json.Unmarshal(v, &n) != nil {
			return invalid("name must be an object")
		}
		u.GivenName, u.FamilyName = n.GivenName, n.FamilyName
		return nil
	case strings.HasPrefix(p, "emails"):
		if !remove {
			if e := emailOf(v); e != "" {
				u.Email = e
			}
		}
		return nil
	}
	return nil // attributes not kept (title, phoneNumbers...) are ignored
}

func patchUser(u *User, op PatchOp) error {
	kind := strings.ToLower(op.Op)
	if kind != "add" && kind != "replace" && kind != "remove" {
		return invalid("op must be add, replace or remove")
	}
	if op.Path != "" {
		return setUser(u, op.Path, op.Value, kind == "remove")
	}
	var attrs map[string]json.RawMessage
	if err := json.Unmarshal(op.Value, &attrs); err != nil {
		return invalid("a PATCH without path needs an object value")
	}
	for k, v := range attrs {
		if err := setUser(u, k, v, false); err != nil {
			return err
		}
	}
	return nil
}

func memberIDs(v json.RawMessage) ([]string, error) {
	var refs []struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(v, &refs); err != nil {
		return nil, invalid("members must be a list of {value}")
	}
	out := make([]string, 0, len(refs))
	for _, r := range refs {
		out = append(out, r.Value)
	}
	return out, nil
}

func patchGroup(g *Group, members []string, op PatchOp) ([]string, error) {
	kind := strings.ToLower(op.Op)
	if kind != "add" && kind != "replace" && kind != "remove" {
		return nil, invalid("op must be add, replace or remove")
	}
	path := strings.TrimSpace(op.Path)
	if id := MemberOfPath(path); id != "" && kind == "remove" {
		return without(members, id), nil
	}
	switch {
	case strings.EqualFold(path, "members"):
		if kind == "remove" && (len(op.Value) == 0 || string(op.Value) == "null") {
			return nil, nil
		}
		ids, err := memberIDs(op.Value)
		if err != nil {
			return nil, err
		}
		switch kind {
		case "add":
			return append(members, ids...), nil
		case "replace":
			return ids, nil
		default:
			for _, id := range ids {
				members = without(members, id)
			}
			return members, nil
		}
	case strings.EqualFold(path, "displayName") && kind != "remove":
		s, err := stringOf(op.Value)
		g.DisplayName = s
		return members, err
	case strings.EqualFold(path, "externalId"):
		if kind == "remove" {
			g.ExternalID = ""
			return members, nil
		}
		s, err := stringOf(op.Value)
		g.ExternalID = s
		return members, err
	case path == "" && kind != "remove":
		var attrs struct {
			DisplayName *string         `json:"displayName"`
			ExternalID  *string         `json:"externalId"`
			Members     json.RawMessage `json:"members"`
		}
		if err := json.Unmarshal(op.Value, &attrs); err != nil {
			return nil, invalid("a PATCH without path needs an object value")
		}
		if attrs.DisplayName != nil {
			g.DisplayName = *attrs.DisplayName
		}
		if attrs.ExternalID != nil {
			g.ExternalID = *attrs.ExternalID
		}
		if len(attrs.Members) > 0 {
			ids, err := memberIDs(attrs.Members)
			if err != nil {
				return nil, err
			}
			if kind == "add" {
				return append(members, ids...), nil
			}
			return ids, nil
		}
		return members, nil
	}
	return nil, ErrBadPath
}
