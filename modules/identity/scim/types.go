// Package scim provisions an organization's members from the company's
// identity provider with SCIM 2.0 (RFC 7643, 7644): Okta, Entra ID,
// JumpCloud, Google... The provider keeps users and groups; this package
// turns them into memberships of an identity organization:
//
//   - an active user is invited (it joins by accepting, so nobody lands in
//     an organization without consent) and a member holds the role of its
//     most privileged mapped group, or the default role;
//   - a deactivated or deleted user leaves the organization;
//   - owners are never changed nor removed by provisioning;
//   - members added by hand and not in the directory stay as they are.
//
// An administrator (members.manage, with sudo to hand out roles) turns it
// on for an organization, maps group names to roles and issues the bearer
// token the provider uses.
package scim

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Kinds of resources.
const (
	KindUser  = "User"
	KindGroup = "Group"
)

// Limits.
const (
	MaxGroupRoles = 100
	tokenPrefix   = "scim_"
)

// Config is an organization's provisioning.
type Config struct {
	OrgID       string            `json:"org_id"`
	DefaultRole string            `json:"default_role"`
	GroupRoles  map[string]string `json:"group_roles"`
	TokenHash   string            `json:"-"`
	TokenHint   string            `json:"token_hint,omitempty"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
	LastUsedAt  *time.Time        `json:"last_used_at,omitempty"`
}

func (c *Config) clone() *Config {
	if c == nil {
		return nil
	}
	out := *c
	out.GroupRoles = make(map[string]string, len(c.GroupRoles))
	for k, v := range c.GroupRoles {
		out.GroupRoles[k] = v
	}
	if c.LastUsedAt != nil {
		t := *c.LastUsedAt
		out.LastUsedAt = &t
	}
	return &out
}

// Resource is a stored user or group. Name is the userName of a user and
// the displayName of a group, unique per organization and kind without
// case; Data is the rest, as JSON.
type Resource struct {
	ID         string
	OrgID      string
	Kind       string
	ExternalID string
	Name       string
	Data       []byte
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

func (r *Resource) clone() *Resource {
	out := *r
	out.Data = append([]byte(nil), r.Data...)
	return &out
}

// Ref points to a user or group.
type Ref struct {
	ID      string
	Display string
}

// User is a provisioned user. Email is where membership goes: the userName
// when it is an address, else the primary e-mail the provider sent.
type User struct {
	ID          string
	ExternalID  string
	UserName    string
	Email       string
	DisplayName string
	GivenName   string
	FamilyName  string
	Active      bool
	Groups      []Ref
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// Group is a provisioned group; its display name maps to a role.
type Group struct {
	ID          string
	ExternalID  string
	DisplayName string
	Members     []Ref
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// Error is a SCIM failure (RFC 7644 §3.12). It also renders as an identity
// style error ({error, code}) on the settings endpoints.
type Error struct {
	Status int
	Type   string // scimType
	Detail string
}

func (e *Error) Error() string   { return "scim: " + e.Detail }
func (e *Error) StatusCode() int { return e.Status }
func (e *Error) Body() any {
	code := strings.ToUpper("SCIM_" + e.Type)
	if e.Type == "" {
		code = "SCIM_ERROR"
	}
	return map[string]string{"error": e.Detail, "code": code}
}

// Is matches by status and type.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Status == e.Status && t.Type == e.Type
}

func scimErr(status int, typ, detail string) *Error {
	return &Error{Status: status, Type: typ, Detail: detail}
}

// Errors.
var (
	ErrNotFound      = scimErr(http.StatusNotFound, "", "resource not found")
	ErrInvalid       = scimErr(http.StatusBadRequest, "invalidValue", "invalid value")
	ErrInvalidSyntax = scimErr(http.StatusBadRequest, "invalidSyntax", "the request body is not valid")
	ErrUniqueness    = scimErr(http.StatusConflict, "uniqueness", "a resource with this name already exists")
	ErrBadFilter     = scimErr(http.StatusBadRequest, "invalidFilter", `only filters like userName eq "value" are supported`)
	ErrBadPath       = scimErr(http.StatusBadRequest, "invalidPath", "unsupported PATCH path")
	ErrInvalidToken  = scimErr(http.StatusUnauthorized, "", "invalid or missing token")
	ErrNotEnabled    = scimErr(http.StatusNotFound, "disabled", "provisioning is off for this organization")
	ErrTooMany       = scimErr(http.StatusBadRequest, "tooMany", "the organization has too many provisioned resources")
	ErrThrottled     = scimErr(http.StatusTooManyRequests, "", "too many requests; try again later")
)

func invalid(detail string) *Error { return scimErr(http.StatusBadRequest, "invalidValue", detail) }

// RoleFor is the most privileged role (first in rank) among the groups'
// mapped roles, or the default role. Group names compare without case.
func (c *Config) RoleFor(rank []string, groups []string) string {
	best := -1
	for _, g := range groups {
		for name, r := range c.GroupRoles {
			if !strings.EqualFold(strings.TrimSpace(name), strings.TrimSpace(g)) {
				continue
			}
			for i, x := range rank {
				if x == r && (best < 0 || i < best) {
					best = i
				}
			}
		}
	}
	if best < 0 {
		return c.DefaultRole
	}
	return rank[best]
}

var filterRe = regexp.MustCompile(`^\s*([A-Za-z][A-Za-z0-9.]*)\s+(?i:eq)\s+"((?:[^"\\]|\\.)*)"\s*$`)

// ParseFilter reads the one filter identity providers send to find a
// resource: `userName eq "x"`, `externalId eq "x"`, `displayName eq "x"`
// or `id eq "x"`. An empty filter matches everything.
func ParseFilter(f string) (attr, value string, err error) {
	if strings.TrimSpace(f) == "" {
		return "", "", nil
	}
	m := filterRe.FindStringSubmatch(f)
	if m == nil {
		return "", "", ErrBadFilter
	}
	switch strings.ToLower(m[1]) {
	case "username":
		attr = "userName"
	case "externalid":
		attr = "externalId"
	case "displayname":
		attr = "displayName"
	case "id":
		attr = "id"
	default:
		return "", "", ErrBadFilter
	}
	return attr, strings.ReplaceAll(strings.ReplaceAll(m[2], `\"`, `"`), `\\`, `\`), nil
}

var memberPathRe = regexp.MustCompile(`^members\[\s*value\s+(?i:eq)\s+"([^"]+)"\s*\]$`)

// MemberOfPath reads `members[value eq "<id>"]` (a group member in a PATCH
// path); "" when the path is something else.
func MemberOfPath(path string) string {
	if m := memberPathRe.FindStringSubmatch(strings.TrimSpace(path)); m != nil {
		return m[1]
	}
	return ""
}

func newToken() (token, hash string) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	token = tokenPrefix + base64.RawURLEncoding.EncodeToString(b)
	return token, HashToken(token)
}

// HashToken is how tokens are stored.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// NameKey is the uniqueness key of a resource name.
func NameKey(name string) string { return strings.ToLower(strings.TrimSpace(name)) }
