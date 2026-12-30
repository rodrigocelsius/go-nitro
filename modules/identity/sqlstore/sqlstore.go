// Package sqlstore is the production identity.Store: BLinq over Postgres or
// SQLite (data/adapter/sql), with the ambient transactions of the database
// handle and goose migrations embedded.
//
//	db, _ := sqladapter.OpenEnv(ctx)
//	_ = sqlstore.Migrate(ctx, db)
//	id, _ := identity.New(cfg, identity.WithStore(sqlstore.New(db)))
package sqlstore

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/rodrigocelsius/go-nitro/blinq/v3/field"
	nitrouuid "github.com/rodrigocelsius/go-nitro/core/v3/uuid"
	pgxadapter "github.com/rodrigocelsius/go-nitro/data/adapter/pgx/v3"
	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
)

// DefaultPrefix of the identity tables.
const DefaultPrefix = "auth_"

type options struct{ prefix string }

// Option customizes New and Migrate.
type Option func(*options)

// WithPrefix changes the table prefix (default "auth_"); use the same in Migrate.
func WithPrefix(p string) Option { return func(o *options) { o.prefix = p } }

// Store implements identity.Store on a SQL database.
type Store struct {
	db         *sqladapter.DB
	prefix     string
	accounts   *sqladapter.Store[accountRow]
	tokens     *sqladapter.Store[tokenRow]
	sessions   *sqladapter.Store[sessionRow]
	roles      *sqladapter.Store[roleRow]
	audit      *sqladapter.Store[auditRow]
	recovery   *sqladapter.Store[recoveryRow]
	external   *sqladapter.Store[externalRow]
	passkeys   *sqladapter.Store[passkeyRow]
	challenges *sqladapter.Store[challengeRow]
	orgs       *sqladapter.Store[orgRow]
	invites    *sqladapter.Store[inviteRow]
	keys       *sqladapter.Store[apiKeyRow]
	o          orgCols
	i          inviteCols
	ak         apiKeyCols
	k          passkeyCols
	ch         challengeCols
	a          accountCols
	x          externalCols
	c          recoveryCols
	t          tokenCols
	s          sessionCols
	r          roleCols
	e          auditCols
}

var _ identity.Store = (*Store)(nil)
var _ identity.TenantSessionStore = (*Store)(nil)

// New returns a Store on db. Run Migrate (or the app's migrations) first.
func New(db *sqladapter.DB, opts ...Option) *Store {
	o := options{prefix: DefaultPrefix}
	for _, fn := range opts {
		fn(&o)
	}
	p := o.prefix
	return &Store{
		db:         db,
		prefix:     p,
		accounts:   sqladapter.StoreOf[accountRow](db, p+"accounts"),
		tokens:     sqladapter.StoreOf[tokenRow](db, p+"tokens"),
		sessions:   sqladapter.StoreOf[sessionRow](db, p+"sessions"),
		roles:      sqladapter.StoreOf[roleRow](db, p+"role_assignments"),
		audit:      sqladapter.StoreOf[auditRow](db, p+"audit"),
		recovery:   sqladapter.StoreOf[recoveryRow](db, p+"recovery_codes"),
		c:          newRecoveryCols(p + "recovery_codes"),
		external:   sqladapter.StoreOf[externalRow](db, p+"identities"),
		x:          newExternalCols(p + "identities"),
		passkeys:   sqladapter.StoreOf[passkeyRow](db, p+"passkeys"),
		k:          newPasskeyCols(p + "passkeys"),
		challenges: sqladapter.StoreOf[challengeRow](db, p+"challenges"),
		ch:         newChallengeCols(p + "challenges"),
		orgs:       sqladapter.StoreOf[orgRow](db, p+"orgs"),
		invites:    sqladapter.StoreOf[inviteRow](db, p+"invitations"),
		keys:       sqladapter.StoreOf[apiKeyRow](db, p+"api_keys"),
		o:          newOrgCols(p + "orgs"),
		i:          newInviteCols(p + "invitations"),
		ak:         newAPIKeyCols(p + "api_keys"),
		a:          newAccountCols(p + "accounts"),
		t:          newTokenCols(p + "tokens"),
		s:          newSessionCols(p + "sessions"),
		r:          newRoleCols(p + "role_assignments"),
		e:          newAuditCols(p + "audit"),
	}
}

// InTx implements identity.Store with the database's ambient transaction.
func (s *Store) InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return s.db.InTx(ctx, fn)
}

func notFound(err error) error {
	if errors.Is(err, pgxadapter.ErrNotFound) {
		return identity.ErrRecordNotFound
	}
	return err
}

// uniqueViolation recognizes duplicate-key errors of Postgres and SQLite.
func uniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	m := strings.ToLower(err.Error())
	return strings.Contains(m, "23505") || strings.Contains(m, "unique constraint") || strings.Contains(m, "duplicate key")
}

// uid parses an id; callers validated it (or generated it).
func uid(s string) nitrouuid.UUID {
	u, _ := nitrouuid.Parse(s)
	return u
}

func utc(t time.Time) time.Time { return t.UTC() }

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func zeroNil(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	u := t.UTC()
	return &u
}

func nilZero(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.UTC()
}

// --- accounts ---

type accountRow struct {
	ID              nitrouuid.UUID `db:"id"`
	Email           string         `db:"email"`
	Name            string         `db:"name"`
	PasswordHash    string         `db:"password_hash"`
	EmailVerifiedAt *time.Time     `db:"email_verified_at"`
	Status          string         `db:"status"`
	SessionsSince   *time.Time     `db:"sessions_since"`
	AuthzVersion    int64          `db:"authz_version"`
	TenantID        string         `db:"tenant_id"`
	MFASecret       string         `db:"mfa_secret"`
	MFAEnabledAt    *time.Time     `db:"mfa_enabled_at"`
	MFALastStep     int64          `db:"mfa_last_step"`
	LastSignInAt    *time.Time     `db:"last_sign_in_at"`
	CreatedAt       time.Time      `db:"created_at"`
	UpdatedAt       time.Time      `db:"updated_at"`
}

type accountCols struct {
	ID, Email, Name, PasswordHash, Status, TenantID, MFASecret field.Field[string]
	EmailVerifiedAt, SessionsSince, LastSignInAt, MFAEnabledAt field.Field[*time.Time]
	AuthzVersion, MFALastStep                                  field.Field[int64]
	UpdatedAt                                                  field.Field[time.Time]
}

func newAccountCols(t string) accountCols {
	return accountCols{
		ID: field.Col[string](t, "id"), Email: field.Col[string](t, "email"), Name: field.Col[string](t, "name"),
		PasswordHash: field.Col[string](t, "password_hash"), Status: field.Col[string](t, "status"),
		TenantID: field.Col[string](t, "tenant_id"), EmailVerifiedAt: field.Col[*time.Time](t, "email_verified_at"),
		SessionsSince: field.Col[*time.Time](t, "sessions_since"), LastSignInAt: field.Col[*time.Time](t, "last_sign_in_at"),
		AuthzVersion: field.Col[int64](t, "authz_version"), UpdatedAt: field.Col[time.Time](t, "updated_at"),
		MFASecret: field.Col[string](t, "mfa_secret"), MFAEnabledAt: field.Col[*time.Time](t, "mfa_enabled_at"),
		MFALastStep: field.Col[int64](t, "mfa_last_step"),
	}
}

func toAccountRow(a *identity.Account) *accountRow {
	return &accountRow{
		ID: uid(a.ID), Email: a.Email, Name: a.Name, PasswordHash: a.PasswordHash, EmailVerifiedAt: utcPtr(a.EmailVerifiedAt),
		Status: string(a.Status), SessionsSince: zeroNil(a.SessionsSince), AuthzVersion: a.AuthzVersion, TenantID: a.TenantID,
		LastSignInAt: utcPtr(a.LastSignInAt), CreatedAt: utc(a.CreatedAt), UpdatedAt: utc(a.UpdatedAt),
		MFASecret: a.MFASecret, MFAEnabledAt: utcPtr(a.MFAEnabledAt), MFALastStep: a.MFALastStep,
	}
}

func (r *accountRow) account() *identity.Account {
	return &identity.Account{
		ID: r.ID.String(), Email: r.Email, Name: r.Name, PasswordHash: r.PasswordHash, EmailVerifiedAt: utcPtr(r.EmailVerifiedAt),
		Status: identity.AccountStatus(r.Status), SessionsSince: nilZero(r.SessionsSince), AuthzVersion: r.AuthzVersion,
		TenantID: r.TenantID, LastSignInAt: utcPtr(r.LastSignInAt), CreatedAt: utc(r.CreatedAt), UpdatedAt: utc(r.UpdatedAt),
		MFASecret: r.MFASecret, MFAEnabledAt: utcPtr(r.MFAEnabledAt), MFALastStep: r.MFALastStep,
	}
}

func (s *Store) CreateAccount(ctx context.Context, a *identity.Account) error {
	_, err := s.accounts.Insert(ctx, toAccountRow(a))
	if uniqueViolation(err) {
		return identity.ErrDuplicateEmail
	}
	return err
}

func (s *Store) AccountByID(ctx context.Context, id string) (*identity.Account, error) {
	if _, err := nitrouuid.Parse(id); err != nil {
		return nil, identity.ErrRecordNotFound
	}
	r, err := s.accounts.FindOne(ctx, s.accounts.Query().Where(s.a.ID.Eq(id)))
	if err != nil {
		return nil, notFound(err)
	}
	return r.account(), nil
}

func (s *Store) AccountByEmail(ctx context.Context, email string) (*identity.Account, error) {
	r, err := s.accounts.FindOne(ctx, s.accounts.Query().Where(s.a.Email.Eq(email)))
	if err != nil {
		return nil, notFound(err)
	}
	return r.account(), nil
}

func (s *Store) UpdateAccount(ctx context.Context, a *identity.Account) error {
	r := toAccountRow(a)
	n, err := s.accounts.UpdateWhere(ctx, s.accounts.Query().Where(s.a.ID.Eq(a.ID)),
		s.a.Email.Set(r.Email), s.a.Name.Set(r.Name), s.a.PasswordHash.Set(r.PasswordHash),
		s.a.EmailVerifiedAt.Set(r.EmailVerifiedAt), s.a.Status.Set(r.Status), s.a.SessionsSince.Set(r.SessionsSince),
		s.a.TenantID.Set(r.TenantID), s.a.LastSignInAt.Set(r.LastSignInAt), s.a.MFASecret.Set(r.MFASecret),
		s.a.MFAEnabledAt.Set(r.MFAEnabledAt), s.a.UpdatedAt.Set(r.UpdatedAt),
	)
	if uniqueViolation(err) {
		return identity.ErrDuplicateEmail
	}
	if err != nil {
		return err
	}
	if n == 0 {
		return identity.ErrRecordNotFound
	}
	return nil
}

func (s *Store) DeleteAccount(ctx context.Context, id string) error {
	if _, err := nitrouuid.Parse(id); err != nil {
		return identity.ErrRecordNotFound
	}
	return s.InTx(ctx, func(ctx context.Context) error {
		// Explicit deletes: SQLite does not enforce ON DELETE CASCADE by default.
		if _, err := s.tokens.DeleteWhere(ctx, s.tokens.Query().Where(s.t.AccountID.Eq(id))); err != nil {
			return err
		}
		if _, err := s.sessions.DeleteWhere(ctx, s.sessions.Query().Where(s.s.AccountID.Eq(id))); err != nil {
			return err
		}
		if _, err := s.roles.DeleteWhere(ctx, s.roles.Query().Where(s.r.AccountID.Eq(id))); err != nil {
			return err
		}
		if _, err := s.audit.DeleteWhere(ctx, s.audit.Query().Where(s.e.AccountID.Eq(id))); err != nil {
			return err
		}
		if _, err := s.recovery.DeleteWhere(ctx, s.recovery.Query().Where(s.c.AccountID.Eq(id))); err != nil {
			return err
		}
		if _, err := s.external.DeleteWhere(ctx, s.external.Query().Where(s.x.AccountID.Eq(id))); err != nil {
			return err
		}
		if _, err := s.passkeys.DeleteWhere(ctx, s.passkeys.Query().Where(s.k.AccountID.Eq(id))); err != nil {
			return err
		}
		if _, err := s.challenges.DeleteWhere(ctx, s.challenges.Query().Where(s.ch.AccountID.Eq(id))); err != nil {
			return err
		}
		n, err := s.accounts.DeleteWhere(ctx, s.accounts.Query().Where(s.a.ID.Eq(id)))
		if err != nil {
			return err
		}
		if n == 0 {
			return identity.ErrRecordNotFound
		}
		return nil
	})
}

// --- MFA ---

// AdvanceMFAStep is a conditional UPDATE: one winner per step.
func (s *Store) AdvanceMFAStep(ctx context.Context, accountID string, step int64) (bool, error) {
	if _, err := nitrouuid.Parse(accountID); err != nil {
		return false, identity.ErrRecordNotFound
	}
	n, err := s.accounts.UpdateWhere(ctx,
		s.accounts.Query().Where(s.a.ID.Eq(accountID)).Where(s.a.MFALastStep.Lt(step)), s.a.MFALastStep.Set(step))
	if err != nil {
		return false, err
	}
	if n == 0 {
		if _, err := s.AccountByID(ctx, accountID); err != nil {
			return false, err
		}
		return false, nil
	}
	return true, nil
}

type recoveryRow struct {
	ID        nitrouuid.UUID `db:"id"`
	AccountID nitrouuid.UUID `db:"account_id"`
	Hash      string         `db:"code_hash"`
	UsedAt    *time.Time     `db:"used_at"`
	CreatedAt time.Time      `db:"created_at"`
}

type recoveryCols struct {
	AccountID, Hash field.Field[string]
	UsedAt          field.Field[*time.Time]
}

func newRecoveryCols(t string) recoveryCols {
	return recoveryCols{AccountID: field.Col[string](t, "account_id"), Hash: field.Col[string](t, "code_hash"), UsedAt: field.Col[*time.Time](t, "used_at")}
}

func (s *Store) ReplaceRecoveryCodes(ctx context.Context, accountID string, hashes []string, now time.Time) error {
	if _, err := nitrouuid.Parse(accountID); err != nil {
		return identity.ErrRecordNotFound
	}
	return s.InTx(ctx, func(ctx context.Context) error {
		if n, err := s.accounts.Count(ctx, s.accounts.Query().Where(s.a.ID.Eq(accountID))); err != nil {
			return err
		} else if n == 0 {
			return identity.ErrRecordNotFound
		}
		if _, err := s.recovery.DeleteWhere(ctx, s.recovery.Query().Where(s.c.AccountID.Eq(accountID))); err != nil {
			return err
		}
		for _, h := range hashes {
			if _, err := s.recovery.Insert(ctx, &recoveryRow{ID: nitrouuid.New(), AccountID: uid(accountID), Hash: h, CreatedAt: utc(now)}); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) UseRecoveryCode(ctx context.Context, accountID, hash string, now time.Time) (bool, error) {
	if _, err := nitrouuid.Parse(accountID); err != nil {
		return false, nil
	}
	used := utc(now)
	n, err := s.recovery.UpdateWhere(ctx,
		s.recovery.Query().Where(s.c.AccountID.Eq(accountID)).Where(s.c.Hash.Eq(hash)).Where(s.c.UsedAt.IsNull()),
		s.c.UsedAt.Set(&used))
	return n > 0, err
}

func (s *Store) RecoveryCodesLeft(ctx context.Context, accountID string) (int, error) {
	if _, err := nitrouuid.Parse(accountID); err != nil {
		return 0, nil
	}
	n, err := s.recovery.Count(ctx, s.recovery.Query().Where(s.c.AccountID.Eq(accountID)).Where(s.c.UsedAt.IsNull()))
	return int(n), err
}

// --- tokens ---

type tokenRow struct {
	ID        nitrouuid.UUID `db:"id"`
	AccountID nitrouuid.UUID `db:"account_id"`
	Purpose   string         `db:"purpose"`
	Hash      string         `db:"token_hash"`
	Payload   string         `db:"payload"`
	ExpiresAt time.Time      `db:"expires_at"`
	UsedAt    *time.Time     `db:"used_at"`
	CreatedAt time.Time      `db:"created_at"`
}

type tokenCols struct {
	AccountID, Purpose, Hash field.Field[string]
	UsedAt                   field.Field[*time.Time]
}

func newTokenCols(t string) tokenCols {
	return tokenCols{
		AccountID: field.Col[string](t, "account_id"), Purpose: field.Col[string](t, "purpose"),
		Hash: field.Col[string](t, "token_hash"), UsedAt: field.Col[*time.Time](t, "used_at"),
	}
}

func (r *tokenRow) token() *identity.Token {
	return &identity.Token{
		ID: r.ID.String(), AccountID: r.AccountID.String(), Purpose: identity.TokenPurpose(r.Purpose), Hash: r.Hash, Payload: r.Payload,
		ExpiresAt: utc(r.ExpiresAt), UsedAt: utcPtr(r.UsedAt), CreatedAt: utc(r.CreatedAt),
	}
}

func (s *Store) CreateToken(ctx context.Context, t *identity.Token) error {
	return s.InTx(ctx, func(ctx context.Context) error {
		now := utc(t.CreatedAt)
		_, err := s.tokens.UpdateWhere(ctx,
			s.tokens.Query().Where(s.t.AccountID.Eq(t.AccountID)).Where(s.t.Purpose.Eq(string(t.Purpose))).Where(s.t.UsedAt.IsNull()),
			s.t.UsedAt.Set(&now))
		if err != nil {
			return err
		}
		_, err = s.tokens.Insert(ctx, &tokenRow{
			ID: uid(t.ID), AccountID: uid(t.AccountID), Purpose: string(t.Purpose), Hash: t.Hash, Payload: t.Payload,
			ExpiresAt: utc(t.ExpiresAt), CreatedAt: now,
		})
		return err
	})
}

// ConsumeToken marks the token used with a conditional UPDATE (one winner
// under concurrency), then reads it and checks the expiry in Go, so no
// timestamp comparison depends on the dialect.
func (s *Store) ConsumeToken(ctx context.Context, purpose identity.TokenPurpose, hash string, now time.Time) (*identity.Token, error) {
	used := utc(now)
	byHash := s.tokens.Query().Where(s.t.Purpose.Eq(string(purpose))).Where(s.t.Hash.Eq(hash))
	n, err := s.tokens.UpdateWhere(ctx, byHash.Where(s.t.UsedAt.IsNull()), s.t.UsedAt.Set(&used))
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, identity.ErrRecordNotFound
	}
	r, err := s.tokens.FindOne(ctx, byHash)
	if err != nil {
		return nil, notFound(err)
	}
	if !used.Before(utc(r.ExpiresAt)) {
		return nil, identity.ErrRecordNotFound
	}
	return r.token(), nil
}

func (s *Store) DeleteTokens(ctx context.Context, accountID string, purpose identity.TokenPurpose) error {
	q := s.tokens.Query().Where(s.t.AccountID.Eq(accountID))
	if purpose != "" {
		q = q.Where(s.t.Purpose.Eq(string(purpose)))
	}
	_, err := s.tokens.DeleteWhere(ctx, q)
	return err
}

// --- sessions ---

type sessionRow struct {
	ID             nitrouuid.UUID `db:"id"`
	AccountID      nitrouuid.UUID `db:"account_id"`
	Kind           string         `db:"kind"`
	SecretHash     string         `db:"secret_hash"`
	PrevSecretHash string         `db:"prev_secret_hash"`
	RotatedAt      *time.Time     `db:"rotated_at"`
	AMR            string         `db:"amr"`
	TenantID       string         `db:"tenant_id"`
	ClientID       string         `db:"client_id"`
	Scopes         string         `db:"scopes"`
	SudoUntil      *time.Time     `db:"sudo_until"`
	UserAgent      string         `db:"user_agent"`
	IP             string         `db:"ip"`
	Remember       bool           `db:"remember"`
	CreatedAt      time.Time      `db:"created_at"`
	LastUsedAt     time.Time      `db:"last_used_at"`
	IdleExpiresAt  time.Time      `db:"idle_expires_at"`
	AbsExpiresAt   time.Time      `db:"abs_expires_at"`
	RevokedAt      *time.Time     `db:"revoked_at"`
	RevokeReason   string         `db:"revoke_reason"`
	Version        int64          `db:"version"`
}

type sessionCols struct {
	ID, AccountID, SecretHash, PrevSecretHash, AMR, TenantID, UserAgent, IP, RevokeReason field.Field[string]
	RotatedAt, SudoUntil, RevokedAt                                                       field.Field[*time.Time]
	LastUsedAt, IdleExpiresAt, AbsExpiresAt, CreatedAt                                    field.Field[time.Time]
	Remember                                                                              field.Field[bool]
	Version                                                                               field.Field[int64]
}

func newSessionCols(t string) sessionCols {
	str := func(c string) field.Field[string] { return field.Col[string](t, c) }
	ptr := func(c string) field.Field[*time.Time] { return field.Col[*time.Time](t, c) }
	ts := func(c string) field.Field[time.Time] { return field.Col[time.Time](t, c) }
	return sessionCols{
		ID: str("id"), AccountID: str("account_id"), SecretHash: str("secret_hash"), PrevSecretHash: str("prev_secret_hash"),
		AMR: str("amr"), TenantID: str("tenant_id"), UserAgent: str("user_agent"), IP: str("ip"), RevokeReason: str("revoke_reason"),
		RotatedAt: ptr("rotated_at"), SudoUntil: ptr("sudo_until"), RevokedAt: ptr("revoked_at"),
		LastUsedAt: ts("last_used_at"), IdleExpiresAt: ts("idle_expires_at"), AbsExpiresAt: ts("abs_expires_at"), CreatedAt: ts("created_at"),
		Remember: field.Col[bool](t, "remember"), Version: field.Col[int64](t, "version"),
	}
}

func toSessionRow(x *identity.Session) *sessionRow {
	return &sessionRow{
		ID: uid(x.ID), AccountID: uid(x.AccountID), Kind: string(x.Kind), SecretHash: x.SecretHash, PrevSecretHash: x.PrevSecretHash,
		RotatedAt: zeroNil(x.RotatedAt), AMR: strings.Join(x.AMR, " "), TenantID: x.TenantID, ClientID: x.ClientID, Scopes: strings.Join(x.Scopes, " "), SudoUntil: zeroNil(x.SudoUntil),
		UserAgent: x.UserAgent, IP: x.IP, Remember: x.Remember, CreatedAt: utc(x.CreatedAt), LastUsedAt: utc(x.LastUsedAt),
		IdleExpiresAt: utc(x.IdleExpiresAt), AbsExpiresAt: utc(x.AbsExpiresAt), RevokedAt: utcPtr(x.RevokedAt),
		RevokeReason: x.RevokeReason, Version: x.Version,
	}
}

func (r *sessionRow) session() *identity.Session {
	return &identity.Session{
		ID: r.ID.String(), AccountID: r.AccountID.String(), Kind: identity.SessionKind(r.Kind), SecretHash: r.SecretHash,
		PrevSecretHash: r.PrevSecretHash, RotatedAt: nilZero(r.RotatedAt), AMR: strings.Fields(r.AMR), TenantID: r.TenantID, ClientID: r.ClientID, Scopes: strings.Fields(r.Scopes),
		SudoUntil: nilZero(r.SudoUntil), UserAgent: r.UserAgent, IP: r.IP, Remember: r.Remember, CreatedAt: utc(r.CreatedAt),
		LastUsedAt: utc(r.LastUsedAt), IdleExpiresAt: utc(r.IdleExpiresAt), AbsExpiresAt: utc(r.AbsExpiresAt),
		RevokedAt: utcPtr(r.RevokedAt), RevokeReason: r.RevokeReason, Version: r.Version,
	}
}

func (s *Store) CreateSession(ctx context.Context, x *identity.Session) error {
	x.Version = 1
	_, err := s.sessions.Insert(ctx, toSessionRow(x))
	return err
}

func (s *Store) SessionByID(ctx context.Context, id string) (*identity.Session, error) {
	if _, err := nitrouuid.Parse(id); err != nil {
		return nil, identity.ErrRecordNotFound
	}
	r, err := s.sessions.FindOne(ctx, s.sessions.Query().Where(s.s.ID.Eq(id)))
	if err != nil {
		return nil, notFound(err)
	}
	return r.session(), nil
}

// UpdateSession is a compare-and-set on version.
func (s *Store) UpdateSession(ctx context.Context, x *identity.Session) error {
	if _, err := nitrouuid.Parse(x.ID); err != nil {
		return identity.ErrRecordNotFound
	}
	r := toSessionRow(x)
	n, err := s.sessions.UpdateWhere(ctx,
		s.sessions.Query().Where(s.s.ID.Eq(x.ID)).Where(s.s.Version.Eq(x.Version)),
		s.s.SecretHash.Set(r.SecretHash), s.s.PrevSecretHash.Set(r.PrevSecretHash), s.s.RotatedAt.Set(r.RotatedAt),
		s.s.AMR.Set(r.AMR), s.s.TenantID.Set(r.TenantID), s.s.SudoUntil.Set(r.SudoUntil), s.s.UserAgent.Set(r.UserAgent),
		s.s.IP.Set(r.IP), s.s.Remember.Set(r.Remember), s.s.LastUsedAt.Set(r.LastUsedAt),
		s.s.IdleExpiresAt.Set(r.IdleExpiresAt), s.s.AbsExpiresAt.Set(r.AbsExpiresAt), s.s.RevokedAt.Set(r.RevokedAt),
		s.s.RevokeReason.Set(r.RevokeReason), s.s.Version.Set(x.Version+1),
	)
	if err != nil {
		return err
	}
	if n == 0 {
		if _, err := s.SessionByID(ctx, x.ID); err != nil {
			return err
		}
		return identity.ErrStaleSession
	}
	x.Version++
	return nil
}

func (s *Store) ListSessions(ctx context.Context, accountID string) ([]*identity.Session, error) {
	rows, err := s.sessions.Find(ctx, s.sessions.Query().
		Where(s.s.AccountID.Eq(accountID)).Where(s.s.RevokedAt.IsNull()).
		OrderBy(s.s.CreatedAt.OrderDesc(), s.s.ID.OrderDesc()).Take(500))
	if err != nil {
		return nil, err
	}
	out := make([]*identity.Session, 0, len(rows))
	for i := range rows {
		out = append(out, rows[i].session())
	}
	return out, nil
}

func (s *Store) RevokeSessions(ctx context.Context, accountID, exceptID, reason string, now time.Time) (int, error) {
	at := utc(now)
	q := s.sessions.Query().Where(s.s.AccountID.Eq(accountID)).Where(s.s.RevokedAt.IsNull())
	if exceptID != "" {
		q = q.Where(s.s.ID.Neq(exceptID))
	}
	n, err := s.sessions.UpdateWhere(ctx, q, s.s.RevokedAt.Set(&at), s.s.RevokeReason.Set(reason), s.s.Version.Inc(1))
	return int(n), err
}

// RevokeTenantSessions implements identity.TenantSessionStore.
func (s *Store) RevokeTenantSessions(ctx context.Context, tenantID, accountID, reason string, now time.Time) ([]string, error) {
	at := utc(now)
	var ids []string
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		q := s.sessions.Query().Where(s.s.TenantID.Eq(tenantID)).Where(s.s.RevokedAt.IsNull())
		if accountID != "" {
			if _, err := nitrouuid.Parse(accountID); err != nil {
				return nil
			}
			q = q.Where(s.s.AccountID.Eq(accountID))
		}
		rows, err := s.sessions.Find(ctx, q.ForUpdate())
		if err != nil || len(rows) == 0 {
			return err
		}
		ids = make([]string, len(rows))
		for i := range rows {
			ids[i] = rows[i].ID.String()
		}
		_, err = s.sessions.UpdateWhere(ctx, s.sessions.Query().Where(s.s.ID.In(ids...)).Where(s.s.RevokedAt.IsNull()),
			s.s.RevokedAt.Set(&at), s.s.RevokeReason.Set(reason), s.s.Version.Inc(1))
		return err
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(ids)
	return ids, nil
}

// --- roles ---

type roleRow struct {
	ID        nitrouuid.UUID `db:"id"`
	AccountID nitrouuid.UUID `db:"account_id"`
	Role      string         `db:"role"`
	TenantID  string         `db:"tenant_id"`
	CreatedAt time.Time      `db:"created_at"`
}

type roleCols struct {
	AccountID, Role, TenantID field.Field[string]
}

func newRoleCols(t string) roleCols {
	return roleCols{AccountID: field.Col[string](t, "account_id"), Role: field.Col[string](t, "role"), TenantID: field.Col[string](t, "tenant_id")}
}

func (s *Store) RolesOf(ctx context.Context, accountID, tenantID string) ([]string, error) {
	tenants := []string{""}
	if tenantID != "" {
		tenants = append(tenants, tenantID)
	}
	rows, err := s.roles.Find(ctx, s.roles.Query().
		Where(s.r.AccountID.Eq(accountID)).Where(s.r.TenantID.In(tenants...)).OrderBy(s.r.Role.OrderAsc()))
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		if len(out) == 0 || out[len(out)-1] != r.Role {
			out = append(out, r.Role)
		}
	}
	return out, nil
}

func (s *Store) TenantsOf(ctx context.Context, accountID string) ([]string, error) {
	if _, err := nitrouuid.Parse(accountID); err != nil {
		return nil, nil
	}
	rows, err := s.roles.Find(ctx, s.roles.Query().
		Where(s.r.AccountID.Eq(accountID)).Where(s.r.TenantID.Neq("")).OrderBy(s.r.TenantID.OrderAsc()))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range rows {
		if len(out) == 0 || out[len(out)-1] != r.TenantID {
			out = append(out, r.TenantID)
		}
	}
	return out, nil
}

func (s *Store) AssignRole(ctx context.Context, accountID, role, tenantID string) error {
	return s.changeRole(ctx, accountID, role, tenantID, true)
}

func (s *Store) UnassignRole(ctx context.Context, accountID, role, tenantID string) error {
	return s.changeRole(ctx, accountID, role, tenantID, false)
}

// changeRole edits one assignment and, when it changed, bumps the
// account's authz_version.
func (s *Store) changeRole(ctx context.Context, accountID, role, tenantID string, add bool) error {
	if _, err := nitrouuid.Parse(accountID); err != nil {
		return identity.ErrRecordNotFound
	}
	return s.InTx(ctx, func(ctx context.Context) error {
		if n, err := s.accounts.Count(ctx, s.accounts.Query().Where(s.a.ID.Eq(accountID))); err != nil {
			return err
		} else if n == 0 {
			return identity.ErrRecordNotFound
		}
		match := s.roles.Query().Where(s.r.AccountID.Eq(accountID)).Where(s.r.Role.Eq(role)).Where(s.r.TenantID.Eq(tenantID))
		exists, err := s.roles.Count(ctx, match)
		if err != nil {
			return err
		}
		switch {
		case add && exists == 0:
			_, err = s.roles.Insert(ctx, &roleRow{ID: nitrouuid.New(), AccountID: uid(accountID), Role: role, TenantID: tenantID, CreatedAt: time.Now().UTC()})
		case !add && exists > 0:
			_, err = s.roles.DeleteWhere(ctx, match)
		default:
			return nil
		}
		if err != nil {
			return err
		}
		_, err = s.accounts.UpdateWhere(ctx, s.accounts.Query().Where(s.a.ID.Eq(accountID)), s.a.AuthzVersion.Inc(1))
		return err
	})
}

// --- audit ---

type auditRow struct {
	ID        nitrouuid.UUID `db:"id"`
	AccountID nitrouuid.UUID `db:"account_id"`
	Type      string         `db:"type"`
	SessionID string         `db:"session_id"`
	Email     string         `db:"email"`
	IP        string         `db:"ip"`
	UserAgent string         `db:"user_agent"`
	Reason    string         `db:"reason"`
	TenantID  string         `db:"tenant_id"`
	CreatedAt time.Time      `db:"created_at"`
}

type auditCols struct {
	ID, AccountID field.Field[string]
	CreatedAt     field.Field[time.Time]
}

func newAuditCols(t string) auditCols {
	return auditCols{ID: field.Col[string](t, "id"), AccountID: field.Col[string](t, "account_id"), CreatedAt: field.Col[time.Time](t, "created_at")}
}

func (s *Store) RecordEvent(ctx context.Context, e identity.Event) error {
	if _, err := nitrouuid.Parse(e.AccountID); err != nil {
		return nil // events without a (valid) account are not stored
	}
	_, err := s.audit.Insert(ctx, &auditRow{
		ID: nitrouuid.New(), AccountID: uid(e.AccountID), Type: string(e.Type), SessionID: e.SessionID, Email: e.Email,
		IP: e.IP, UserAgent: e.UserAgent, Reason: e.Reason, TenantID: e.TenantID, CreatedAt: utc(e.At),
	})
	return err
}

func (s *Store) ListEvents(ctx context.Context, accountID string, limit int) ([]identity.Event, error) {
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	if _, err := nitrouuid.Parse(accountID); err != nil {
		return nil, nil
	}
	rows, err := s.audit.Find(ctx, s.audit.Query().Where(s.e.AccountID.Eq(accountID)).OrderBy(s.e.CreatedAt.OrderDesc(), s.e.ID.OrderDesc()).Take(limit))
	if err != nil {
		return nil, err
	}
	out := make([]identity.Event, 0, len(rows))
	for _, r := range rows {
		out = append(out, identity.Event{
			Type: identity.EventType(r.Type), AccountID: r.AccountID.String(), SessionID: r.SessionID, Email: r.Email,
			IP: r.IP, UserAgent: r.UserAgent, Reason: r.Reason, TenantID: r.TenantID, At: utc(r.CreatedAt),
		})
	}
	return out, nil
}

func (s *Store) PruneEvents(ctx context.Context, before time.Time) (int, error) {
	n, err := s.audit.DeleteWhere(ctx, s.audit.Query().Where(s.e.CreatedAt.Lt(utc(before))))
	return int(n), err
}

// --- external identities ---

type externalRow struct {
	ID        nitrouuid.UUID `db:"id"`
	AccountID nitrouuid.UUID `db:"account_id"`
	Provider  string         `db:"provider"`
	Subject   string         `db:"subject"`
	Email     string         `db:"email"`
	CreatedAt time.Time      `db:"created_at"`
}

func (r *externalRow) identity() *identity.ExternalIdentity {
	return &identity.ExternalIdentity{
		ID: r.ID.String(), AccountID: r.AccountID.String(), Provider: r.Provider, Subject: r.Subject,
		Email: r.Email, CreatedAt: r.CreatedAt.UTC(),
	}
}

type externalCols struct {
	ID, AccountID, Provider, Subject field.Field[string]
	CreatedAt                        field.Field[time.Time]
}

func newExternalCols(t string) externalCols {
	return externalCols{
		ID: field.Col[string](t, "id"), AccountID: field.Col[string](t, "account_id"),
		Provider: field.Col[string](t, "provider"), Subject: field.Col[string](t, "subject"),
		CreatedAt: field.Col[time.Time](t, "created_at"),
	}
}

func (s *Store) CreateExternalIdentity(ctx context.Context, x *identity.ExternalIdentity) error {
	if _, err := nitrouuid.Parse(x.AccountID); err != nil {
		return identity.ErrRecordNotFound
	}
	return s.InTx(ctx, func(ctx context.Context) error {
		if n, err := s.accounts.Count(ctx, s.accounts.Query().Where(s.a.ID.Eq(x.AccountID))); err != nil {
			return err
		} else if n == 0 {
			return identity.ErrRecordNotFound
		}
		_, err := s.external.Insert(ctx, &externalRow{
			ID: uid(x.ID), AccountID: uid(x.AccountID), Provider: x.Provider, Subject: x.Subject,
			Email: x.Email, CreatedAt: utc(x.CreatedAt),
		})
		if uniqueViolation(err) {
			return identity.ErrDuplicateIdentity
		}
		return err
	})
}

func (s *Store) ExternalIdentityBySubject(ctx context.Context, provider, subject string) (*identity.ExternalIdentity, error) {
	r, err := s.external.FindOne(ctx, s.external.Query().Where(s.x.Provider.Eq(provider)).Where(s.x.Subject.Eq(subject)))
	if err != nil {
		return nil, notFound(err)
	}
	return r.identity(), nil
}

func (s *Store) ExternalIdentitiesOf(ctx context.Context, accountID string) ([]*identity.ExternalIdentity, error) {
	if _, err := nitrouuid.Parse(accountID); err != nil {
		return nil, nil
	}
	rows, err := s.external.Find(ctx, s.external.Query().Where(s.x.AccountID.Eq(accountID)).
		OrderBy(s.x.CreatedAt.OrderAsc(), s.x.ID.OrderAsc()))
	if err != nil {
		return nil, err
	}
	out := make([]*identity.ExternalIdentity, 0, len(rows))
	for i := range rows {
		out = append(out, rows[i].identity())
	}
	return out, nil
}

func (s *Store) DeleteExternalIdentity(ctx context.Context, accountID, id string) error {
	if _, err := nitrouuid.Parse(accountID); err != nil {
		return identity.ErrRecordNotFound
	}
	if _, err := nitrouuid.Parse(id); err != nil {
		return identity.ErrRecordNotFound
	}
	n, err := s.external.DeleteWhere(ctx, s.external.Query().Where(s.x.ID.Eq(id)).Where(s.x.AccountID.Eq(accountID)))
	if err != nil {
		return err
	}
	if n == 0 {
		return identity.ErrRecordNotFound
	}
	return nil
}

// --- passkeys ---

type passkeyRow struct {
	ID           nitrouuid.UUID `db:"id"`
	AccountID    nitrouuid.UUID `db:"account_id"`
	CredentialID string         `db:"credential_id"`
	Name         string         `db:"name"`
	Credential   string         `db:"credential"`
	Synced       bool           `db:"synced"`
	CreatedAt    time.Time      `db:"created_at"`
	LastUsedAt   *time.Time     `db:"last_used_at"`
}

func (r *passkeyRow) passkey() *identity.Passkey {
	return &identity.Passkey{
		ID: r.ID.String(), AccountID: r.AccountID.String(), CredentialID: r.CredentialID, Name: r.Name,
		Credential: r.Credential, Synced: r.Synced, CreatedAt: utc(r.CreatedAt), LastUsedAt: utcPtr(r.LastUsedAt),
	}
}

type passkeyCols struct {
	ID, AccountID, CredentialID, Name, Credential field.Field[string]
	Synced                                        field.Field[bool]
	CreatedAt                                     field.Field[time.Time]
	LastUsedAt                                    field.Field[*time.Time]
}

func newPasskeyCols(t string) passkeyCols {
	return passkeyCols{
		ID: field.Col[string](t, "id"), AccountID: field.Col[string](t, "account_id"),
		CredentialID: field.Col[string](t, "credential_id"), Name: field.Col[string](t, "name"),
		Credential: field.Col[string](t, "credential"), Synced: field.Col[bool](t, "synced"),
		CreatedAt: field.Col[time.Time](t, "created_at"), LastUsedAt: field.Col[*time.Time](t, "last_used_at"),
	}
}

func (s *Store) CreatePasskey(ctx context.Context, p *identity.Passkey) error {
	if _, err := nitrouuid.Parse(p.AccountID); err != nil {
		return identity.ErrRecordNotFound
	}
	return s.InTx(ctx, func(ctx context.Context) error {
		if n, err := s.accounts.Count(ctx, s.accounts.Query().Where(s.a.ID.Eq(p.AccountID))); err != nil {
			return err
		} else if n == 0 {
			return identity.ErrRecordNotFound
		}
		// Checked first: in Postgres a failed INSERT aborts the transaction.
		if n, err := s.passkeys.Count(ctx, s.passkeys.Query().Where(s.k.CredentialID.Eq(p.CredentialID))); err != nil {
			return err
		} else if n > 0 {
			return identity.ErrDuplicatePasskey
		}
		_, err := s.passkeys.Insert(ctx, &passkeyRow{
			ID: uid(p.ID), AccountID: uid(p.AccountID), CredentialID: p.CredentialID, Name: p.Name,
			Credential: p.Credential, Synced: p.Synced, CreatedAt: utc(p.CreatedAt), LastUsedAt: utcPtr(p.LastUsedAt),
		})
		if uniqueViolation(err) {
			return identity.ErrDuplicatePasskey
		}
		return err
	})
}

func (s *Store) PasskeyByCredentialID(ctx context.Context, credentialID string) (*identity.Passkey, error) {
	r, err := s.passkeys.FindOne(ctx, s.passkeys.Query().Where(s.k.CredentialID.Eq(credentialID)))
	if err != nil {
		return nil, notFound(err)
	}
	return r.passkey(), nil
}

func (s *Store) PasskeysOf(ctx context.Context, accountID string) ([]*identity.Passkey, error) {
	if _, err := nitrouuid.Parse(accountID); err != nil {
		return nil, nil
	}
	rows, err := s.passkeys.Find(ctx, s.passkeys.Query().Where(s.k.AccountID.Eq(accountID)).
		OrderBy(s.k.CreatedAt.OrderAsc(), s.k.ID.OrderAsc()))
	if err != nil {
		return nil, err
	}
	out := make([]*identity.Passkey, 0, len(rows))
	for i := range rows {
		out = append(out, rows[i].passkey())
	}
	return out, nil
}

func (s *Store) UpdatePasskey(ctx context.Context, p *identity.Passkey) error {
	if _, err := nitrouuid.Parse(p.ID); err != nil {
		return identity.ErrRecordNotFound
	}
	n, err := s.passkeys.UpdateWhere(ctx, s.passkeys.Query().Where(s.k.ID.Eq(p.ID)),
		s.k.Name.Set(p.Name), s.k.Credential.Set(p.Credential), s.k.Synced.Set(p.Synced), s.k.LastUsedAt.Set(utcPtr(p.LastUsedAt)))
	if err != nil {
		return err
	}
	if n == 0 {
		return identity.ErrRecordNotFound
	}
	return nil
}

func (s *Store) DeletePasskey(ctx context.Context, accountID, id string) error {
	if _, err := nitrouuid.Parse(accountID); err != nil {
		return identity.ErrRecordNotFound
	}
	if _, err := nitrouuid.Parse(id); err != nil {
		return identity.ErrRecordNotFound
	}
	n, err := s.passkeys.DeleteWhere(ctx, s.passkeys.Query().Where(s.k.ID.Eq(id)).Where(s.k.AccountID.Eq(accountID)))
	if err != nil {
		return err
	}
	if n == 0 {
		return identity.ErrRecordNotFound
	}
	return nil
}

// --- ceremonies ---

type challengeRow struct {
	ID        nitrouuid.UUID `db:"id"`
	Purpose   string         `db:"purpose"`
	Hash      string         `db:"challenge_hash"`
	AccountID string         `db:"account_id"`
	SessionID string         `db:"session_id"`
	State     string         `db:"state"`
	ExpiresAt time.Time      `db:"expires_at"`
	CreatedAt time.Time      `db:"created_at"`
}

type challengeCols struct {
	ID, Hash, AccountID field.Field[string]
	ExpiresAt           field.Field[time.Time]
}

func newChallengeCols(t string) challengeCols {
	return challengeCols{
		ID: field.Col[string](t, "id"), Hash: field.Col[string](t, "challenge_hash"),
		AccountID: field.Col[string](t, "account_id"), ExpiresAt: field.Col[time.Time](t, "expires_at"),
	}
}

func (s *Store) CreateChallenge(ctx context.Context, c *identity.Challenge) error {
	return s.InTx(ctx, func(ctx context.Context) error {
		if _, err := s.challenges.DeleteWhere(ctx, s.challenges.Query().Where(s.ch.ExpiresAt.Lte(utc(c.CreatedAt)))); err != nil {
			return err
		}
		_, err := s.challenges.Insert(ctx, &challengeRow{
			ID: uid(c.ID), Purpose: string(c.Purpose), Hash: c.Hash, AccountID: c.AccountID, SessionID: c.SessionID,
			State: c.State, ExpiresAt: utc(c.ExpiresAt), CreatedAt: utc(c.CreatedAt),
		})
		return err
	})
}

// ConsumeChallenge reads the row, then deletes it by id: only the caller
// whose DELETE removed it wins. The expiry is checked in Go.
func (s *Store) ConsumeChallenge(ctx context.Context, hash string, now time.Time) (*identity.Challenge, error) {
	r, err := s.challenges.FindOne(ctx, s.challenges.Query().Where(s.ch.Hash.Eq(hash)))
	if err != nil {
		return nil, notFound(err)
	}
	n, err := s.challenges.DeleteWhere(ctx, s.challenges.Query().Where(s.ch.ID.Eq(r.ID.String())))
	if err != nil {
		return nil, err
	}
	if n == 0 || !utc(now).Before(utc(r.ExpiresAt)) {
		return nil, identity.ErrRecordNotFound
	}
	return &identity.Challenge{
		ID: r.ID.String(), Purpose: identity.TokenPurpose(r.Purpose), Hash: r.Hash, AccountID: r.AccountID,
		SessionID: r.SessionID, State: r.State, ExpiresAt: utc(r.ExpiresAt), CreatedAt: utc(r.CreatedAt),
	}, nil
}

// --- organizations ---

// orgRow names the deletion fields Removed*: a DeletedAt field would make
// BLinq treat the table as soft-deleted and hide deleted organizations.
type orgRow struct {
	ID           nitrouuid.UUID `db:"id"`
	Name         string         `db:"name"`
	Slug         string         `db:"slug"`
	CreatedBy    string         `db:"created_by"`
	CreatedAt    time.Time      `db:"created_at"`
	UpdatedAt    time.Time      `db:"updated_at"`
	RemovedAt    *time.Time     `db:"removed_at"`
	RemovedBy    string         `db:"removed_by"`
	RemovedRoles string         `db:"removed_roles"`
}

type orgCols struct {
	ID, Name, Slug, DeletedBy, DeletedRoles field.Field[string]
	CreatedAt, UpdatedAt                    field.Field[time.Time]
	DeletedAt                               field.Field[*time.Time]
}

func newOrgCols(t string) orgCols {
	return orgCols{
		ID: field.Col[string](t, "id"), Name: field.Col[string](t, "name"), Slug: field.Col[string](t, "slug"),
		DeletedBy: field.Col[string](t, "removed_by"), DeletedRoles: field.Col[string](t, "removed_roles"),
		CreatedAt: field.Col[time.Time](t, "created_at"), UpdatedAt: field.Col[time.Time](t, "updated_at"), DeletedAt: field.Col[*time.Time](t, "removed_at"),
	}
}

// encodeRoles stores role assignments as "account role tenant" lines.
func encodeRoles(rs []identity.RoleAssignment) string {
	var b strings.Builder
	for _, r := range rs {
		b.WriteString(r.AccountID + " " + r.Role + " " + r.TenantID + "\n")
	}
	return b.String()
}

func decodeRoles(s string) []identity.RoleAssignment {
	var out []identity.RoleAssignment
	for _, line := range strings.Split(s, "\n") {
		f := strings.Fields(line)
		if len(f) == 3 {
			out = append(out, identity.RoleAssignment{AccountID: f[0], Role: f[1], TenantID: f[2]})
		}
	}
	return out
}

func (r *orgRow) org() *identity.Organization {
	return &identity.Organization{
		ID: r.ID.String(), Name: r.Name, Slug: r.Slug, CreatedBy: r.CreatedBy, CreatedAt: utc(r.CreatedAt), UpdatedAt: utc(r.UpdatedAt),
		DeletedAt: utcPtr(r.RemovedAt), DeletedBy: r.RemovedBy, DeletedRoles: decodeRoles(r.RemovedRoles),
	}
}

func (s *Store) CreateOrg(ctx context.Context, o *identity.Organization) error {
	_, err := s.orgs.Insert(ctx, &orgRow{
		ID: uid(o.ID), Name: o.Name, Slug: o.Slug, CreatedBy: o.CreatedBy, CreatedAt: utc(o.CreatedAt), UpdatedAt: utc(o.UpdatedAt),
		RemovedAt: utcPtr(o.DeletedAt), RemovedBy: o.DeletedBy, RemovedRoles: encodeRoles(o.DeletedRoles),
	})
	if uniqueViolation(err) {
		return identity.ErrDuplicateSlug
	}
	return err
}

func (s *Store) OrgByID(ctx context.Context, id string) (*identity.Organization, error) {
	if _, err := nitrouuid.Parse(id); err != nil {
		return nil, identity.ErrRecordNotFound
	}
	r, err := s.orgs.FindOne(ctx, s.orgs.Query().Where(s.o.ID.Eq(id)))
	if err != nil {
		return nil, notFound(err)
	}
	return r.org(), nil
}

func (s *Store) OrgBySlug(ctx context.Context, slug string) (*identity.Organization, error) {
	if slug == "" {
		return nil, identity.ErrRecordNotFound
	}
	r, err := s.orgs.FindOne(ctx, s.orgs.Query().Where(s.o.Slug.Eq(slug)))
	if err != nil {
		return nil, notFound(err)
	}
	return r.org(), nil
}

func (s *Store) UpdateOrg(ctx context.Context, o *identity.Organization) error {
	if _, err := nitrouuid.Parse(o.ID); err != nil {
		return identity.ErrRecordNotFound
	}
	n, err := s.orgs.UpdateWhere(ctx, s.orgs.Query().Where(s.o.ID.Eq(o.ID)), s.o.Name.Set(o.Name), s.o.Slug.Set(o.Slug),
		s.o.UpdatedAt.Set(utc(o.UpdatedAt)), s.o.DeletedAt.Set(utcPtr(o.DeletedAt)), s.o.DeletedBy.Set(o.DeletedBy),
		s.o.DeletedRoles.Set(encodeRoles(o.DeletedRoles)))
	if uniqueViolation(err) {
		return identity.ErrDuplicateSlug
	}
	if err != nil {
		return err
	}
	if n == 0 {
		return identity.ErrRecordNotFound
	}
	return nil
}

func (s *Store) DeletedOrgs(ctx context.Context, after, before time.Time, limit int) ([]*identity.Organization, error) {
	a, b := utc(after), utc(before)
	q := s.orgs.Query().Where(s.o.DeletedAt.IsNotNull()).Where(s.o.DeletedAt.Gte(&a)).Where(s.o.DeletedAt.Lt(&b)).
		OrderBy(s.o.DeletedAt.OrderAsc(), s.o.ID.OrderAsc())
	if limit > 0 {
		q = q.Take(limit)
	}
	rows, err := s.orgs.Find(ctx, q)
	if err != nil {
		return nil, err
	}
	out := make([]*identity.Organization, 0, len(rows))
	for i := range rows {
		out = append(out, rows[i].org())
	}
	return out, nil
}

// ListOrgs implements identity.OrgLister.
func (s *Store) ListOrgs(ctx context.Context, after string, limit int) ([]*identity.Organization, error) {
	q := s.orgs.Query().Where(s.o.DeletedAt.IsNull()).OrderBy(s.o.CreatedAt.OrderAsc(), s.o.ID.OrderAsc())
	if after != "" {
		from, err := s.OrgByID(ctx, after)
		if errors.Is(err, identity.ErrRecordNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		at := utc(from.CreatedAt)
		q = q.Where(s.o.CreatedAt.Gt(at).Or(s.o.CreatedAt.Eq(at).And(s.o.ID.Gt(from.ID))))
	}
	if limit > 0 {
		q = q.Take(limit)
	}
	rows, err := s.orgs.Find(ctx, q)
	if err != nil {
		return nil, err
	}
	out := make([]*identity.Organization, 0, len(rows))
	for i := range rows {
		out = append(out, rows[i].org())
	}
	return out, nil
}

func (s *Store) PurgeOrg(ctx context.Context, id string) error {
	if _, err := nitrouuid.Parse(id); err != nil {
		return identity.ErrRecordNotFound
	}
	return s.InTx(ctx, func(ctx context.Context) error {
		if _, err := s.roles.DeleteWhere(ctx, s.roles.Query().Where(s.r.TenantID.Eq(id))); err != nil {
			return err
		}
		if _, err := s.invites.DeleteWhere(ctx, s.invites.Query().Where(s.i.OrgID.Eq(id))); err != nil {
			return err
		}
		if _, err := s.keys.DeleteWhere(ctx, s.keys.Query().Where(s.ak.OrgID.Eq(id))); err != nil {
			return err
		}
		n, err := s.orgs.DeleteWhere(ctx, s.orgs.Query().Where(s.o.ID.Eq(id)))
		if err != nil {
			return err
		}
		if n == 0 {
			return identity.ErrRecordNotFound
		}
		return nil
	})
}

func (s *Store) TenantRoles(ctx context.Context, tenantID string) ([]identity.RoleAssignment, error) {
	rows, err := s.roles.Find(ctx, s.roles.Query().Where(s.r.TenantID.Eq(tenantID)).
		OrderBy(s.r.AccountID.OrderAsc(), s.r.Role.OrderAsc()))
	if err != nil {
		return nil, err
	}
	out := make([]identity.RoleAssignment, 0, len(rows))
	for _, r := range rows {
		out = append(out, identity.RoleAssignment{AccountID: r.AccountID.String(), Role: r.Role, TenantID: r.TenantID})
	}
	return out, nil
}

// --- invitations ---

type inviteRow struct {
	ID         nitrouuid.UUID `db:"id"`
	OrgID      nitrouuid.UUID `db:"org_id"`
	Email      string         `db:"email"`
	Role       string         `db:"role"`
	Hash       string         `db:"token_hash"`
	InvitedBy  string         `db:"invited_by"`
	ExpiresAt  time.Time      `db:"expires_at"`
	AcceptedAt *time.Time     `db:"accepted_at"`
	CreatedAt  time.Time      `db:"created_at"`
}

func (r *inviteRow) invitation() *identity.Invitation {
	return &identity.Invitation{
		ID: r.ID.String(), OrgID: r.OrgID.String(), Email: r.Email, Role: r.Role, Hash: r.Hash, InvitedBy: r.InvitedBy,
		ExpiresAt: utc(r.ExpiresAt), AcceptedAt: utcPtr(r.AcceptedAt), CreatedAt: utc(r.CreatedAt),
	}
}

type inviteCols struct {
	ID, OrgID, Email, Hash field.Field[string]
	AcceptedAt             field.Field[*time.Time]
	CreatedAt              field.Field[time.Time]
}

func newInviteCols(t string) inviteCols {
	return inviteCols{
		ID: field.Col[string](t, "id"), OrgID: field.Col[string](t, "org_id"), Email: field.Col[string](t, "email"),
		Hash: field.Col[string](t, "token_hash"), AcceptedAt: field.Col[*time.Time](t, "accepted_at"),
		CreatedAt: field.Col[time.Time](t, "created_at"),
	}
}

func (s *Store) CreateInvitation(ctx context.Context, inv *identity.Invitation) error {
	return s.InTx(ctx, func(ctx context.Context) error {
		if _, err := s.invites.DeleteWhere(ctx, s.invites.Query().Where(s.i.OrgID.Eq(inv.OrgID)).
			Where(s.i.Email.Eq(inv.Email)).Where(s.i.AcceptedAt.IsNull())); err != nil {
			return err
		}
		_, err := s.invites.Insert(ctx, &inviteRow{
			ID: uid(inv.ID), OrgID: uid(inv.OrgID), Email: inv.Email, Role: inv.Role, Hash: inv.Hash, InvitedBy: inv.InvitedBy,
			ExpiresAt: utc(inv.ExpiresAt), AcceptedAt: utcPtr(inv.AcceptedAt), CreatedAt: utc(inv.CreatedAt),
		})
		return err
	})
}

func (s *Store) InvitationByHash(ctx context.Context, hash string) (*identity.Invitation, error) {
	r, err := s.invites.FindOne(ctx, s.invites.Query().Where(s.i.Hash.Eq(hash)))
	if err != nil {
		return nil, notFound(err)
	}
	return r.invitation(), nil
}

func (s *Store) InvitationsOf(ctx context.Context, orgID string) ([]*identity.Invitation, error) {
	if _, err := nitrouuid.Parse(orgID); err != nil {
		return nil, nil
	}
	rows, err := s.invites.Find(ctx, s.invites.Query().Where(s.i.OrgID.Eq(orgID)).Where(s.i.AcceptedAt.IsNull()).
		OrderBy(s.i.CreatedAt.OrderAsc(), s.i.ID.OrderAsc()))
	if err != nil {
		return nil, err
	}
	out := make([]*identity.Invitation, 0, len(rows))
	for i := range rows {
		out = append(out, rows[i].invitation())
	}
	return out, nil
}

func (s *Store) AcceptInvitation(ctx context.Context, id string, now time.Time) (bool, error) {
	if _, err := nitrouuid.Parse(id); err != nil {
		return false, nil
	}
	at := utc(now)
	n, err := s.invites.UpdateWhere(ctx, s.invites.Query().Where(s.i.ID.Eq(id)).Where(s.i.AcceptedAt.IsNull()), s.i.AcceptedAt.Set(&at))
	return n == 1, err
}

func (s *Store) DeleteInvitation(ctx context.Context, orgID, id string) error {
	if _, err := nitrouuid.Parse(orgID); err != nil {
		return identity.ErrRecordNotFound
	}
	if _, err := nitrouuid.Parse(id); err != nil {
		return identity.ErrRecordNotFound
	}
	n, err := s.invites.DeleteWhere(ctx, s.invites.Query().Where(s.i.ID.Eq(id)).Where(s.i.OrgID.Eq(orgID)).Where(s.i.AcceptedAt.IsNull()))
	if err != nil {
		return err
	}
	if n == 0 {
		return identity.ErrRecordNotFound
	}
	return nil
}

// --- API keys ---

type apiKeyRow struct {
	ID          nitrouuid.UUID `db:"id"`
	OrgID       nitrouuid.UUID `db:"org_id"`
	Name        string         `db:"name"`
	Hash        string         `db:"key_hash"`
	Hint        string         `db:"hint"`
	Permissions string         `db:"permissions"`
	CreatedBy   string         `db:"created_by"`
	ExpiresAt   *time.Time     `db:"expires_at"`
	RevokedAt   *time.Time     `db:"revoked_at"`
	LastUsedAt  *time.Time     `db:"last_used_at"`
	CreatedAt   time.Time      `db:"created_at"`
}

func (r *apiKeyRow) key() *identity.APIKey {
	var perms []string
	if r.Permissions != "" {
		perms = strings.Split(r.Permissions, " ")
	}
	return &identity.APIKey{
		ID: r.ID.String(), OrgID: r.OrgID.String(), Name: r.Name, Hash: r.Hash, Hint: r.Hint, Permissions: perms,
		CreatedBy: r.CreatedBy, ExpiresAt: utcPtr(r.ExpiresAt), RevokedAt: utcPtr(r.RevokedAt),
		LastUsedAt: utcPtr(r.LastUsedAt), CreatedAt: utc(r.CreatedAt),
	}
}

type apiKeyCols struct {
	ID, OrgID, Hash       field.Field[string]
	RevokedAt, LastUsedAt field.Field[*time.Time]
	CreatedAt             field.Field[time.Time]
}

func newAPIKeyCols(t string) apiKeyCols {
	return apiKeyCols{
		ID: field.Col[string](t, "id"), OrgID: field.Col[string](t, "org_id"), Hash: field.Col[string](t, "key_hash"),
		RevokedAt: field.Col[*time.Time](t, "revoked_at"), LastUsedAt: field.Col[*time.Time](t, "last_used_at"),
		CreatedAt: field.Col[time.Time](t, "created_at"),
	}
}

func (s *Store) CreateAPIKey(ctx context.Context, k *identity.APIKey) error {
	_, err := s.keys.Insert(ctx, &apiKeyRow{
		ID: uid(k.ID), OrgID: uid(k.OrgID), Name: k.Name, Hash: k.Hash, Hint: k.Hint, Permissions: strings.Join(k.Permissions, " "),
		CreatedBy: k.CreatedBy, ExpiresAt: utcPtr(k.ExpiresAt), RevokedAt: utcPtr(k.RevokedAt), LastUsedAt: utcPtr(k.LastUsedAt),
		CreatedAt: utc(k.CreatedAt),
	})
	return err
}

func (s *Store) APIKeyByHash(ctx context.Context, hash string) (*identity.APIKey, error) {
	r, err := s.keys.FindOne(ctx, s.keys.Query().Where(s.ak.Hash.Eq(hash)))
	if err != nil {
		return nil, notFound(err)
	}
	return r.key(), nil
}

func (s *Store) APIKeysOf(ctx context.Context, orgID string) ([]*identity.APIKey, error) {
	if _, err := nitrouuid.Parse(orgID); err != nil {
		return nil, nil
	}
	rows, err := s.keys.Find(ctx, s.keys.Query().Where(s.ak.OrgID.Eq(orgID)).Where(s.ak.RevokedAt.IsNull()).
		OrderBy(s.ak.CreatedAt.OrderAsc(), s.ak.ID.OrderAsc()))
	if err != nil {
		return nil, err
	}
	out := make([]*identity.APIKey, 0, len(rows))
	for i := range rows {
		out = append(out, rows[i].key())
	}
	return out, nil
}

func (s *Store) RevokeAPIKey(ctx context.Context, orgID, id string, now time.Time) error {
	if _, err := nitrouuid.Parse(orgID); err != nil {
		return identity.ErrRecordNotFound
	}
	if _, err := nitrouuid.Parse(id); err != nil {
		return identity.ErrRecordNotFound
	}
	at := utc(now)
	n, err := s.keys.UpdateWhere(ctx, s.keys.Query().Where(s.ak.ID.Eq(id)).Where(s.ak.OrgID.Eq(orgID)).Where(s.ak.RevokedAt.IsNull()), s.ak.RevokedAt.Set(&at))
	if err != nil {
		return err
	}
	if n == 0 {
		return identity.ErrRecordNotFound
	}
	return nil
}

func (s *Store) TouchAPIKey(ctx context.Context, id string, now time.Time) error {
	if _, err := nitrouuid.Parse(id); err != nil {
		return identity.ErrRecordNotFound
	}
	at := utc(now)
	n, err := s.keys.UpdateWhere(ctx, s.keys.Query().Where(s.ak.ID.Eq(id)), s.ak.LastUsedAt.Set(&at))
	if err != nil {
		return err
	}
	if n == 0 {
		return identity.ErrRecordNotFound
	}
	return nil
}
