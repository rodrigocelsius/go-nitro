package identity

import (
	"slices"
	"time"
)

// Organization is a tenant that accounts belong to (row of auth_orgs). Its
// ID is the tenant id of its role assignments, sessions and API keys.
type Organization struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedBy string    `json:"-"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// RoleAssignment is one role of an account, globally (TenantID "") or in a tenant.
type RoleAssignment struct {
	AccountID string
	Role      string
	TenantID  string
}

// Invitation asks someone, by e-mail, to join an organization with a role
// (row of auth_invitations). Only the SHA-256 of its token is stored.
type Invitation struct {
	ID         string     `json:"id"`
	OrgID      string     `json:"-"`
	Email      string     `json:"email"`
	Role       string     `json:"role"`
	Hash       string     `json:"-"`
	InvitedBy  string     `json:"-"`
	ExpiresAt  time.Time  `json:"expires_at"`
	AcceptedAt *time.Time `json:"-"`
	CreatedAt  time.Time  `json:"created_at"`
}

// APIKey is a credential of an organization for machines (row of
// auth_api_keys): it holds Permissions, not roles. Only the SHA-256 of the
// secret is stored; Hint is its last characters.
type APIKey struct {
	ID          string     `json:"id"`
	OrgID       string     `json:"-"`
	Name        string     `json:"name"`
	Hash        string     `json:"-"`
	Hint        string     `json:"hint"`
	Permissions []string   `json:"permissions"`
	CreatedBy   string     `json:"-"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	RevokedAt   *time.Time `json:"-"`
	LastUsedAt  *time.Time `json:"last_used_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

func timePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	c := *t
	return &c
}

func (i *Invitation) clone() *Invitation {
	c := *i
	c.AcceptedAt = timePtr(i.AcceptedAt)
	return &c
}

func (k *APIKey) clone() *APIKey {
	c := *k
	c.Permissions = slices.Clone(k.Permissions)
	c.ExpiresAt, c.RevokedAt, c.LastUsedAt = timePtr(k.ExpiresAt), timePtr(k.RevokedAt), timePtr(k.LastUsedAt)
	return &c
}

// Active reports whether the key authenticates at now.
func (k *APIKey) Active(now time.Time) bool {
	return k.RevokedAt == nil && (k.ExpiresAt == nil || now.Before(*k.ExpiresAt))
}
