package identity

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"

	nitrouuid "github.com/rodrigocelsius/go-nitro/core/v3/uuid"
)

// Organization lifecycle errors.
var (
	ErrSlugTaken  = newError(http.StatusConflict, "SLUG_TAKEN", "the slug is already in use")
	ErrOrgDeleted = newError(http.StatusConflict, "ORG_DELETED", "the organization was deleted")
	// ErrDuplicateSlug is returned by stores when another organization has the slug.
	ErrDuplicateSlug = errors.New("identity: duplicate organization slug")
)

var slugPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,46}[a-z0-9])?$`)

// ValidSlug reports whether s can be an organization slug: 1 to 48
// lowercase letters, digits and inner hyphens.
func ValidSlug(s string) bool { return slugPattern.MatchString(s) }

// Slugify turns a name into a slug candidate ("Acme Café Ltda." →
// "acme-cafe-ltda"); "org" when nothing is left.
func Slugify(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range norm.NFD.String(strings.ToLower(name)) {
		switch {
		case unicode.Is(unicode.Mn, r):
			continue
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		default:
			if b.Len() > 0 && !dash {
				b.WriteByte('-')
				dash = true
			}
		}
		if b.Len() >= 40 {
			break
		}
	}
	s := strings.Trim(b.String(), "-")
	if s == "" {
		return "org"
	}
	return s
}

func slugSuffix() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}

// OrgInput creates or changes an organization. Empty fields are left as
// they are on update; on create an empty Slug is derived from the name.
type OrgInput struct {
	Name string
	Slug string
	// ID presets the organization id (a UUID) for CreateOrgFor, so the app can
	// write its own rows for the tenant in the same transaction. Empty: a new
	// UUID v7. CreateOrgWith ignores it.
	ID string
}

// CreateOrgWith creates an organization with the caller as its owner. A
// given slug must be free (ErrSlugTaken); a derived one gets a random
// suffix when taken.
func (id *Identity) CreateOrgWith(ctx context.Context, p *Principal, in OrgInput, m Meta) (*Organization, error) {
	ctx, sp := span(ctx, "create_org")
	defer sp.End()
	if err := id.orgsOn(); err != nil {
		return nil, err
	}
	if err := sessionPrincipal(p); err != nil {
		return nil, err
	}
	if p.ClientID != "" {
		return nil, ErrForbidden
	}
	a, err := id.account(ctx, p)
	if err != nil {
		return nil, err
	}
	if ok, retry, err := id.limiter.Allow(ctx, "org_create:"+a.ID, orgsPerHour, time.Hour); err != nil {
		return nil, internal(err)
	} else if !ok {
		return nil, tooMany(retry)
	}
	in.ID = ""
	return id.createOrg(ctx, a, p.SessionID, in, m)
}

// CreateOrgFor creates an organization owned by ownerAccountID without a
// session: for the app's own flows (provisioning a tenant, a platform admin),
// typically with WithoutOrgCreation. It is not rate limited; guard the route
// that leads here. in.ID may preset the organization id. Inside a transaction
// of the same database (sqlstore), it joins it.
func (id *Identity) CreateOrgFor(ctx context.Context, ownerAccountID string, in OrgInput, m Meta) (*Organization, error) {
	ctx, sp := span(ctx, "create_org_for")
	defer sp.End()
	if err := id.orgsOn(); err != nil {
		return nil, err
	}
	if in.ID != "" {
		u, err := nitrouuid.Parse(in.ID)
		if err != nil {
			return nil, invalidInput("id: a UUID is required")
		}
		in.ID = u.String()
	}
	a, err := id.store.AccountByID(ctx, ownerAccountID)
	if errors.Is(err, ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, internal(err)
	}
	return id.createOrg(ctx, a, "", in, m)
}

func (id *Identity) createOrg(ctx context.Context, a *Account, sessionID string, in OrgInput, m Meta) (*Organization, error) {
	name, err := orgName(in.Name)
	if err != nil {
		return nil, err
	}
	explicit := in.Slug != ""
	slug := in.Slug
	if explicit && !ValidSlug(slug) {
		return nil, invalidInput("slug: 1 to 48 lowercase letters, digits and hyphens")
	}
	if !explicit {
		slug = Slugify(name)
	}
	now := id.now()
	oid := in.ID
	if oid == "" {
		oid = newID()
	}
	o := &Organization{ID: oid, Name: name, Slug: slug, CreatedBy: a.ID, CreatedAt: now, UpdatedAt: now}
	for attempt := 0; ; attempt++ {
		err = id.store.InTx(ctx, func(ctx context.Context) error {
			if err := id.store.CreateOrg(ctx, o); err != nil {
				return err
			}
			if err := id.store.AssignRole(ctx, a.ID, id.orgs.owner, o.ID); err != nil {
				return err
			}
			id.emit(ctx, Event{Type: EventOrgCreated, AccountID: a.ID, SessionID: sessionID, Email: a.Email, IP: m.IP, UserAgent: m.UserAgent, TenantID: o.ID, Reason: name})
			return nil
		})
		if errors.Is(err, ErrDuplicateSlug) && !explicit && attempt < 4 {
			o.Slug = strings.TrimRight(slug[:min(len(slug), 41)], "-") + "-" + slugSuffix()
			continue
		}
		break
	}
	id.azCache.forget(a.ID)
	if errors.Is(err, ErrDuplicateSlug) {
		return nil, ErrSlugTaken
	}
	if err != nil {
		return nil, internal(err)
	}
	return o, nil
}

// UpdateOrg changes an organization's name and/or slug (orgs.manage).
func (id *Identity) UpdateOrg(ctx context.Context, p *Principal, orgID string, in OrgInput, m Meta) (*Organization, error) {
	sc, err := id.inOrg(ctx, p, orgID)
	if err != nil {
		return nil, err
	}
	if err := sc.require(PermOrgsManage); err != nil {
		return nil, err
	}
	if p.ClientID != "" {
		return nil, ErrForbidden
	}
	if in.Name == "" && in.Slug == "" {
		return nil, invalidInput("name or slug is required")
	}
	if in.Name != "" {
		if sc.org.Name, err = orgName(in.Name); err != nil {
			return nil, err
		}
	}
	if in.Slug != "" {
		if !ValidSlug(in.Slug) {
			return nil, invalidInput("slug: 1 to 48 lowercase letters, digits and hyphens")
		}
		sc.org.Slug = in.Slug
	}
	sc.org.UpdatedAt = id.now()
	err = id.store.InTx(ctx, func(ctx context.Context) error {
		if err := id.store.UpdateOrg(ctx, sc.org); err != nil {
			return err
		}
		id.emit(ctx, Event{Type: EventOrgUpdated, AccountID: sc.account.ID, SessionID: p.SessionID, IP: m.IP, UserAgent: m.UserAgent, TenantID: orgID, Reason: sc.org.Name})
		return nil
	})
	if errors.Is(err, ErrDuplicateSlug) {
		return nil, ErrSlugTaken
	}
	if err != nil {
		return nil, internal(err)
	}
	return sc.org, nil
}

// OrgBySlug returns one of the caller's organizations by its slug.
func (id *Identity) OrgBySlug(ctx context.Context, p *Principal, slug string) (*Organization, error) {
	if err := id.orgsOn(); err != nil {
		return nil, err
	}
	if !ValidSlug(slug) {
		return nil, ErrNotFound
	}
	o, err := id.store.OrgBySlug(ctx, slug)
	if errors.Is(err, ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, internal(err)
	}
	return id.Org(ctx, p, o.ID)
}

// LookupOrg finds an organization by id or slug without checking the
// caller (operators, internal services). Deleted organizations are
// returned too: check DeletedAt.
func (id *Identity) LookupOrg(ctx context.Context, idOrSlug string) (*Organization, error) {
	if err := id.orgsOn(); err != nil {
		return nil, err
	}
	var (
		o   *Organization
		err error
	)
	if ValidSlug(idOrSlug) && len(idOrSlug) != 36 {
		o, err = id.store.OrgBySlug(ctx, idOrSlug)
	} else {
		o, err = id.store.OrgByID(ctx, idOrSlug)
	}
	if errors.Is(err, ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, internal(err)
	}
	return o, nil
}

// MaxListOrgs is the largest page of ListOrgs.
const MaxListOrgs = 200

// ListOrgs lists every live organization, oldest first, without checking the
// caller: for a platform administrator's console. after is the id of the last
// organization of the previous page ("" = the first page); limit is 1 to
// MaxListOrgs. It needs a store with OrgLister (memory and sqlstore have it).
func (id *Identity) ListOrgs(ctx context.Context, after string, limit int) ([]*Organization, error) {
	if err := id.orgsOn(); err != nil {
		return nil, err
	}
	l, ok := id.store.(OrgLister)
	if !ok {
		return nil, internal(errors.New("identity: the store does not implement OrgLister"))
	}
	if limit < 1 || limit > MaxListOrgs {
		limit = MaxListOrgs
	}
	list, err := l.ListOrgs(ctx, after, limit)
	if err != nil {
		return nil, internal(err)
	}
	if list == nil {
		list = []*Organization{}
	}
	return list, nil
}

// DeleteOrg deletes an organization (orgs.manage, sudo). Its members lose
// their roles there at once and its API keys and invitations stop
// working; an owner may restore it within Config.OrgRestoreWindow
// (RestoreOrg), after which PurgeDeletedOrgs removes it for good.
func (id *Identity) DeleteOrg(ctx context.Context, p *Principal, orgID string, m Meta) error {
	ctx, sp := span(ctx, "delete_org")
	defer sp.End()
	sc, err := id.inOrg(ctx, p, orgID)
	if err != nil {
		return err
	}
	if p.ClientID != "" {
		return ErrForbidden
	}
	if err := sc.require(PermOrgsManage); err != nil {
		return err
	}
	if _, err := id.requireSudo(ctx, p); err != nil {
		return err
	}
	var members []string
	err = id.withOrgLocked(ctx, orgID, func(ctx context.Context) error {
		o, err := id.store.OrgByID(ctx, orgID)
		if err != nil {
			return err
		}
		if o.DeletedAt != nil {
			return ErrNotFound
		}
		roles, err := id.store.TenantRoles(ctx, orgID)
		if err != nil {
			return err
		}
		now := id.now()
		o.DeletedAt, o.DeletedBy, o.DeletedRoles, o.UpdatedAt = &now, sc.account.ID, roles, now
		if err := id.store.UpdateOrg(ctx, o); err != nil {
			return err
		}
		for _, r := range roles {
			if err := id.store.UnassignRole(ctx, r.AccountID, r.Role, orgID); err != nil {
				return err
			}
			if !slices.Contains(members, r.AccountID) {
				members = append(members, r.AccountID)
			}
		}
		id.emit(ctx, Event{Type: EventOrgDeleted, AccountID: sc.account.ID, SessionID: p.SessionID, Email: sc.account.Email, IP: m.IP, UserAgent: m.UserAgent, TenantID: orgID, Reason: o.Name})
		return nil
	})
	for _, a := range members {
		id.azCache.forget(a)
	}
	id.keyCache.forgetOrg(orgID)
	if errors.Is(err, ErrNotFound) {
		return err
	}
	return internal(err)
}

// DeletedOrgs lists the organizations the caller owned that were deleted
// and can still be restored, newest first, with RestoreUntil set.
func (id *Identity) DeletedOrgs(ctx context.Context, p *Principal) ([]*Organization, error) {
	if err := id.orgsOn(); err != nil {
		return nil, err
	}
	if err := sessionPrincipal(p); err != nil {
		return nil, err
	}
	if p.ClientID != "" {
		return nil, ErrForbidden
	}
	now := id.now()
	list, err := id.store.DeletedOrgs(ctx, now.Add(-id.cfg.OrgRestoreWindow), now.Add(time.Second), 1000)
	if err != nil {
		return nil, internal(err)
	}
	out := []*Organization{}
	for _, o := range list {
		if !id.wasOwner(o, p.AccountID) {
			continue
		}
		until := o.DeletedAt.Add(id.cfg.OrgRestoreWindow)
		o.RestoreUntil = &until
		out = append(out, o)
	}
	slices.SortFunc(out, func(a, b *Organization) int { return b.DeletedAt.Compare(*a.DeletedAt) })
	return out, nil
}

func (id *Identity) wasOwner(o *Organization, accountID string) bool {
	for _, r := range o.DeletedRoles {
		if r.AccountID == accountID && r.Role == id.orgs.owner {
			return true
		}
	}
	return false
}

// RestoreOrg brings back an organization the caller owned, deleted less
// than Config.OrgRestoreWindow ago (sudo): members get their roles back.
// API keys work again; invitations sent before the deletion stay valid
// until they expire.
func (id *Identity) RestoreOrg(ctx context.Context, p *Principal, orgID string, m Meta) (*Organization, error) {
	ctx, sp := span(ctx, "restore_org")
	defer sp.End()
	if err := id.orgsOn(); err != nil {
		return nil, err
	}
	if err := sessionPrincipal(p); err != nil {
		return nil, err
	}
	if p.ClientID != "" {
		return nil, ErrForbidden
	}
	if !validTenant(orgID) || orgID == "" {
		return nil, ErrNotFound
	}
	// Whoever cannot restore it learns nothing, sudo or not.
	if o, err := id.store.OrgByID(ctx, orgID); err != nil || o.DeletedAt == nil || !id.wasOwner(o, p.AccountID) {
		if err != nil && !errors.Is(err, ErrRecordNotFound) {
			return nil, internal(err)
		}
		return nil, ErrNotFound
	}
	if _, err := id.requireSudo(ctx, p); err != nil {
		return nil, err
	}
	var (
		out     *Organization
		members []string
	)
	err := id.withOrgLocked(ctx, orgID, func(ctx context.Context) error {
		o, err := id.store.OrgByID(ctx, orgID)
		if errors.Is(err, ErrRecordNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		now := id.now()
		if o.DeletedAt == nil || !id.wasOwner(o, p.AccountID) || !now.Before(o.DeletedAt.Add(id.cfg.OrgRestoreWindow)) {
			return ErrNotFound
		}
		for _, r := range o.DeletedRoles {
			if !id.az.HasRole(r.Role) {
				continue // the role was removed since
			}
			if err := id.store.AssignRole(ctx, r.AccountID, r.Role, orgID); err != nil {
				if errors.Is(err, ErrRecordNotFound) {
					continue // the account was deleted since
				}
				return err
			}
			if !slices.Contains(members, r.AccountID) {
				members = append(members, r.AccountID)
			}
		}
		o.DeletedAt, o.DeletedBy, o.DeletedRoles, o.UpdatedAt = nil, "", nil, now
		if err := id.store.UpdateOrg(ctx, o); err != nil {
			return err
		}
		id.emit(ctx, Event{Type: EventOrgRestored, AccountID: p.AccountID, SessionID: p.SessionID, IP: m.IP, UserAgent: m.UserAgent, TenantID: orgID, Reason: o.Name})
		out = o
		return nil
	})
	for _, a := range members {
		id.azCache.forget(a)
	}
	id.keyCache.forgetOrg(orgID)
	if errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if err != nil {
		return nil, internal(err)
	}
	return out, nil
}

// PurgeDeletedOrgs removes for good the organizations deleted more than
// Config.OrgRestoreWindow ago, with their invitations and API keys, and
// returns how many it removed. Run it periodically (like PruneAudit).
func (id *Identity) PurgeDeletedOrgs(ctx context.Context) (int, error) {
	if err := id.orgsOn(); err != nil {
		return 0, err
	}
	cutoff := id.now().Add(-id.cfg.OrgRestoreWindow)
	n := 0
	for {
		list, err := id.store.DeletedOrgs(ctx, time.Time{}, cutoff, 100)
		if err != nil {
			return n, internal(err)
		}
		if len(list) == 0 {
			return n, nil
		}
		for _, o := range list {
			err := id.store.InTx(ctx, func(ctx context.Context) error {
				if err := id.store.PurgeOrg(ctx, o.ID); err != nil {
					return err
				}
				id.emit(ctx, Event{Type: EventOrgPurged, AccountID: o.DeletedBy, TenantID: o.ID, Reason: o.Name})
				return nil
			})
			if err != nil && !errors.Is(err, ErrRecordNotFound) {
				return n, internal(err)
			}
			n++
		}
		if len(list) < 100 {
			return n, nil
		}
	}
}
