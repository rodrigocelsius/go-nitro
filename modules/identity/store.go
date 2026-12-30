package identity

import (
	"context"
	"time"
)

// Store persists accounts, one-time tokens, sessions and role assignments.
// NewMemoryStore serves development and tests; identity/sqlstore serves
// production. Methods return ErrRecordNotFound, ErrDuplicateEmail or
// ErrStaleSession (possibly wrapped) for the documented cases, and must be
// safe for concurrent use. Returned values are copies the caller may modify.
type Store interface {
	// InTx runs fn as one unit of work: every call made with the ctx handed
	// to fn joins it, an error rolls everything back, and nitro.AfterCommit
	// callbacks registered inside run after the commit.
	InTx(ctx context.Context, fn func(ctx context.Context) error) error

	CreateAccount(ctx context.Context, a *Account) error // ErrDuplicateEmail
	AccountByID(ctx context.Context, id string) (*Account, error)
	AccountByEmail(ctx context.Context, email string) (*Account, error)
	// UpdateAccount writes the account (ErrDuplicateEmail) except
	// AuthzVersion and MFALastStep, which only role changes and
	// AdvanceMFAStep move: a stale copy never rewinds them.
	UpdateAccount(ctx context.Context, a *Account) error
	// DeleteAccount removes the account with its tokens, sessions, roles,
	// links, passkeys and challenges.
	DeleteAccount(ctx context.Context, id string) error

	// CreateToken stores t and invalidates every unused token of the same
	// account and purpose: only the newest link works.
	CreateToken(ctx context.Context, t *Token) error
	// ConsumeToken atomically marks the unused, unexpired token with this
	// purpose and hash as used at now and returns it; ErrRecordNotFound when
	// none qualifies (unknown, expired or already used).
	ConsumeToken(ctx context.Context, purpose TokenPurpose, hash string, now time.Time) (*Token, error)
	// DeleteTokens removes the account's tokens of one purpose ("" = all).
	DeleteTokens(ctx context.Context, accountID string, purpose TokenPurpose) error

	CreateSession(ctx context.Context, s *Session) error
	SessionByID(ctx context.Context, id string) (*Session, error)
	// UpdateSession saves s when the stored Version equals s.Version and
	// increments it (in s too); otherwise ErrStaleSession.
	UpdateSession(ctx context.Context, s *Session) error
	// ListSessions returns the account's sessions that are not revoked.
	ListSessions(ctx context.Context, accountID string) ([]*Session, error)
	// RevokeSessions revokes every unrevoked session of the account except
	// exceptID ("" = none) and returns how many it revoked.
	RevokeSessions(ctx context.Context, accountID, exceptID, reason string, now time.Time) (int, error)

	// RolesOf returns the roles assigned to the account globally (tenant "")
	// plus those in tenantID when it is not empty.
	RolesOf(ctx context.Context, accountID, tenantID string) ([]string, error)
	// AdvanceMFAStep sets the account's MFALastStep to step if step is
	// greater (compare-and-set), reporting whether it did: a TOTP code is
	// accepted once even across replicas. ErrRecordNotFound for no account.
	AdvanceMFAStep(ctx context.Context, accountID string, step int64) (bool, error)
	// ReplaceRecoveryCodes replaces the account's recovery codes (hashes);
	// none removes them.
	ReplaceRecoveryCodes(ctx context.Context, accountID string, hashes []string, now time.Time) error
	// UseRecoveryCode marks the unused code with hash used, reporting
	// whether one was (one winner under concurrency).
	UseRecoveryCode(ctx context.Context, accountID, hash string, now time.Time) (bool, error)
	// RecoveryCodesLeft counts the account's unused recovery codes.
	RecoveryCodesLeft(ctx context.Context, accountID string) (int, error)

	// TenantsOf returns the tenants where the account has a role, sorted.
	TenantsOf(ctx context.Context, accountID string) ([]string, error)
	AssignRole(ctx context.Context, accountID, role, tenantID string) error
	UnassignRole(ctx context.Context, accountID, role, tenantID string) error

	// CreateExternalIdentity links an account to a provider subject;
	// ErrDuplicateIdentity when the provider subject is linked already.
	CreateExternalIdentity(ctx context.Context, x *ExternalIdentity) error
	// ExternalIdentityBySubject finds the link of a provider subject.
	ExternalIdentityBySubject(ctx context.Context, provider, subject string) (*ExternalIdentity, error)
	// ExternalIdentitiesOf lists the account's links, oldest first.
	ExternalIdentitiesOf(ctx context.Context, accountID string) ([]*ExternalIdentity, error)
	// DeleteExternalIdentity removes one of the account's links
	// (ErrRecordNotFound when the account has no link with that id).
	DeleteExternalIdentity(ctx context.Context, accountID, id string) error

	// CreatePasskey stores a passkey; ErrDuplicatePasskey when its
	// CredentialID is registered already, ErrRecordNotFound for no account.
	CreatePasskey(ctx context.Context, p *Passkey) error
	// PasskeyByCredentialID finds a passkey by its credential id.
	PasskeyByCredentialID(ctx context.Context, credentialID string) (*Passkey, error)
	// PasskeysOf lists the account's passkeys, oldest first.
	PasskeysOf(ctx context.Context, accountID string) ([]*Passkey, error)
	// UpdatePasskey writes the passkey's Name, Credential, Synced and
	// LastUsedAt (ErrRecordNotFound when it is gone).
	UpdatePasskey(ctx context.Context, p *Passkey) error
	// DeletePasskey removes one of the account's passkeys
	// (ErrRecordNotFound when the account has no passkey with that id).
	DeletePasskey(ctx context.Context, accountID, id string) error

	// CreateChallenge stores the state of a ceremony and deletes expired
	// ones. Its AccountID may be empty (a sign-in has no account yet).
	CreateChallenge(ctx context.Context, c *Challenge) error
	// ConsumeChallenge atomically deletes the challenge with this hash and
	// returns it when it had not expired at now: one caller wins, every
	// other gets ErrRecordNotFound.
	ConsumeChallenge(ctx context.Context, hash string, now time.Time) (*Challenge, error)

	// CreateOrg stores an organization (ErrDuplicateSlug).
	CreateOrg(ctx context.Context, o *Organization) error
	// OrgByID finds an organization (ErrRecordNotFound).
	OrgByID(ctx context.Context, id string) (*Organization, error)
	// OrgBySlug finds an organization by its slug (ErrRecordNotFound).
	OrgBySlug(ctx context.Context, slug string) (*Organization, error)
	// UpdateOrg writes the organization's Name, Slug, UpdatedAt and
	// deletion fields (ErrDuplicateSlug).
	UpdateOrg(ctx context.Context, o *Organization) error
	// DeletedOrgs lists organizations whose DeletedAt is in [after, before),
	// oldest first, at most limit.
	DeletedOrgs(ctx context.Context, after, before time.Time, limit int) ([]*Organization, error)
	// PurgeOrg removes an organization with its role assignments,
	// invitations and API keys (ErrRecordNotFound).
	PurgeOrg(ctx context.Context, id string) error
	// TenantRoles lists the role assignments in tenantID, by account then role.
	TenantRoles(ctx context.Context, tenantID string) ([]RoleAssignment, error)

	// CreateInvitation stores an invitation and deletes the pending ones
	// for the same organization and e-mail address.
	CreateInvitation(ctx context.Context, inv *Invitation) error
	// InvitationByHash finds an invitation by the hash of its token.
	InvitationByHash(ctx context.Context, hash string) (*Invitation, error)
	// InvitationsOf lists the organization's pending invitations, oldest first.
	InvitationsOf(ctx context.Context, orgID string) ([]*Invitation, error)
	// AcceptInvitation marks a pending invitation accepted at now,
	// reporting whether it did (one winner under concurrency).
	AcceptInvitation(ctx context.Context, id string, now time.Time) (bool, error)
	// DeleteInvitation removes a pending invitation of the organization
	// (ErrRecordNotFound when there is none with that id).
	DeleteInvitation(ctx context.Context, orgID, id string) error

	// CreateAPIKey stores an API key.
	CreateAPIKey(ctx context.Context, k *APIKey) error
	// APIKeyByHash finds an API key by the hash of its secret.
	APIKeyByHash(ctx context.Context, hash string) (*APIKey, error)
	// APIKeysOf lists the organization's keys that are not revoked, oldest first.
	APIKeysOf(ctx context.Context, orgID string) ([]*APIKey, error)
	// RevokeAPIKey revokes an unrevoked key of the organization at now
	// (ErrRecordNotFound when there is none with that id).
	RevokeAPIKey(ctx context.Context, orgID, id string, now time.Time) error
	// TouchAPIKey sets the key's LastUsedAt.
	TouchAPIKey(ctx context.Context, id string, now time.Time) error

	// RecordEvent appends e to the account's audit trail (Config.Audit).
	RecordEvent(ctx context.Context, e Event) error
	// ListEvents returns the account's newest events, at most limit.
	ListEvents(ctx context.Context, accountID string, limit int) ([]Event, error)
	// PruneEvents deletes events older than before and returns how many.
	PruneEvents(ctx context.Context, before time.Time) (int, error)
}

// TenantSessionStore is an optional Store extension for
// Identity.EndTenantSessions. MemoryStore and sqlstore implement it.
type TenantSessionStore interface {
	// RevokeTenantSessions revokes the unrevoked sessions whose active tenant
	// is tenantID (only accountID's when it is not empty) and returns their ids.
	RevokeTenantSessions(ctx context.Context, tenantID, accountID, reason string, now time.Time) ([]string, error)
}

// OrgLister is an optional Store extension for Identity.ListOrgs.
// MemoryStore and sqlstore implement it.
type OrgLister interface {
	// ListOrgs lists organizations that are not deleted, by CreatedAt then
	// id, after the organization with id after ("" = from the first; an
	// unknown id gives an empty page), at most limit.
	ListOrgs(ctx context.Context, after string, limit int) ([]*Organization, error)
}
