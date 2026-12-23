package identity

import (
	"context"
	"time"
)

// EventType names something that happened to an account.
type EventType string

const (
	EventRegistered       EventType = "registered"
	EventEmailVerified    EventType = "email_verified"
	EventLoginSucceeded   EventType = "login_succeeded"
	EventLoginFailed      EventType = "login_failed"
	EventLogout           EventType = "logout"
	EventLogoutAll        EventType = "logout_all"
	EventSessionRevoked   EventType = "session_revoked"
	EventRefreshReused    EventType = "refresh_reused"
	EventPasswordReset    EventType = "password_reset"
	EventPasswordChanged  EventType = "password_changed"
	EventSudoConfirmed    EventType = "sudo_confirmed"
	EventEmailChangeAsked EventType = "email_change_requested"
	EventEmailChanged     EventType = "email_changed"
	EventProfileUpdated   EventType = "profile_updated"
	EventAccountDeleted   EventType = "account_deleted"
	EventAccountDisabled  EventType = "account_disabled"
	EventRoleAssigned     EventType = "role_assigned"
	EventRoleUnassigned   EventType = "role_unassigned"
	EventTenantSwitched   EventType = "tenant_switched"
	EventAccountEnabled   EventType = "account_enabled"
	EventMFAEnabled       EventType = "mfa_enabled"
	EventMFADisabled      EventType = "mfa_disabled"
	EventRecoveryCodeUsed EventType = "recovery_code_used"
	EventRecoveryCodesNew EventType = "recovery_codes_regenerated"
	EventIdentityLinked   EventType = "identity_linked"
	EventIdentityUnlinked EventType = "identity_unlinked"
	EventPasskeyAdded     EventType = "passkey_added"
	EventPasskeyRemoved   EventType = "passkey_removed"
	EventOrgCreated       EventType = "org_created"
	EventOrgUpdated       EventType = "org_updated"
	EventMemberInvited    EventType = "member_invited"
	EventInvitationUsed   EventType = "invitation_accepted"
	EventMemberRemoved    EventType = "member_removed"
	EventAPIKeyCreated    EventType = "api_key_created"
	EventAPIKeyRevoked    EventType = "api_key_revoked"
	// EventSessionIssued: an extension started a session (IssueSession);
	// Reason holds the OAuth client and scopes when delegated.
	EventSessionIssued EventType = "session_issued"
	EventOrgDeleted    EventType = "org_deleted"
	EventOrgRestored   EventType = "org_restored"
	// EventOrgPurged: PurgeDeletedOrgs removed the organization; AccountID
	// is whoever deleted it.
	EventOrgPurged EventType = "org_purged"
)

// Event is published after the change commits (see Hooks.OnEvent). It never
// carries passwords, tokens or other secrets.
type Event struct {
	Type      EventType
	AccountID string // empty for a failed login on an unknown address
	SessionID string
	Email     string
	IP        string
	UserAgent string
	At        time.Time
	// Reason details some events: why a login failed or a session ended,
	// the role assigned or unassigned.
	Reason string
	// TenantID is the tenant of a role change or tenant switch.
	TenantID string
}

// Hooks let the app take part in the account lifecycle.
type Hooks struct {
	// OnRegister runs inside the registration transaction, after the account
	// row exists: create the app's profile row here. An error rolls the
	// registration back and is returned to the caller.
	OnRegister func(ctx context.Context, a *Account) error
	// OnDeleteAccount runs inside the deletion transaction, before the
	// account row goes: delete or anonymize the app's data. An error aborts.
	OnDeleteAccount func(ctx context.Context, a *Account) error
	// OnExportAccount adds the app's data about the account to its export
	// (GET {prefix}/me/export), as JSON-encodable data.
	OnExportAccount func(ctx context.Context, a *Account) (any, error)
	// OnEvent receives every event after its transaction commits (audit log,
	// metrics, queue). It runs synchronously: keep it fast.
	OnEvent func(ctx context.Context, e Event)
	// OnEventTx receives every event where it happens, inside the change's
	// transaction when there is one (ctx carries it): write a transactional
	// outbox here, so the event commits or rolls back with the change. It
	// runs before OnEvent. Its error is logged; on Postgres a failed
	// statement also aborts the transaction, so the change fails with it.
	OnEventTx func(ctx context.Context, e Event) error
	// TenantMember decides whether the account belongs to tenantID (POST
	// {prefix}/tenant, MountAdmin scoping) when the app keeps memberships
	// itself (organizations). By default an account belongs to its own
	// TenantID and to every tenant where it has a role.
	TenantMember func(ctx context.Context, accountID, tenantID string) (bool, error)
}
