package identity_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/identitytest"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

func TestSlugify(t *testing.T) {
	for in, want := range map[string]string{
		"Acme Café Ltda.": "acme-cafe-ltda",
		"  ---  ":         "org",
		"São João 2026":   "sao-joao-2026",
		"ÁÉÍ":             "aei",
	} {
		if got := identity.Slugify(in); got != want {
			t.Errorf("Slugify(%q) = %q, want %q", in, got, want)
		}
	}
	if s := identity.Slugify(strings.Repeat("a", 200)); len(s) > 40 || !identity.ValidSlug(s) {
		t.Fatalf("long slug = %q", s)
	}
	for _, bad := range []string{"", "-a", "a-", "A", "a_b", strings.Repeat("a", 49)} {
		if identity.ValidSlug(bad) {
			t.Errorf("ValidSlug(%q) = true", bad)
		}
	}
}

func TestOrgSlugs(t *testing.T) {
	k := newOrgKit(t, identity.Config{})
	ana := k.user(t, "ana@example.com")
	o, err := k.ID.CreateOrg(ctx, ana, "Acme Café", meta())
	if err != nil || o.Slug != "acme-cafe" {
		t.Fatalf("CreateOrg = %+v, %v", o, err)
	}
	// A derived slug that is taken gets a suffix; an explicit one is refused.
	o2, err := k.ID.CreateOrg(ctx, ana, "Acme Café", meta())
	if err != nil || !strings.HasPrefix(o2.Slug, "acme-cafe-") || !identity.ValidSlug(o2.Slug) {
		t.Fatalf("second CreateOrg = %+v, %v", o2, err)
	}
	if _, err := k.ID.CreateOrgWith(ctx, ana, identity.OrgInput{Name: "X", Slug: "acme-cafe"}, meta()); !errors.Is(err, identity.ErrSlugTaken) {
		t.Fatalf("explicit taken slug = %v", err)
	}
	if _, err := k.ID.CreateOrgWith(ctx, ana, identity.OrgInput{Name: "X", Slug: "Bad Slug"}, meta()); err == nil {
		t.Fatal("invalid slug accepted")
	}
	ana = k.relogin(t, "ana@example.com")
	if got, err := k.ID.OrgBySlug(ctx, ana, "acme-cafe"); err != nil || got.ID != o.ID {
		t.Fatalf("OrgBySlug = %+v, %v", got, err)
	}
	bob := k.user(t, "bob@example.com")
	if _, err := k.ID.OrgBySlug(ctx, bob, "acme-cafe"); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("OrgBySlug by a stranger = %v", err)
	}
	up, err := k.ID.UpdateOrg(ctx, ana, o.ID, identity.OrgInput{Slug: "acme"}, meta())
	if err != nil || up.Slug != "acme" || up.Name != "Acme Café" {
		t.Fatalf("UpdateOrg slug = %+v, %v", up, err)
	}
	if _, err := k.ID.UpdateOrg(ctx, ana, o2.ID, identity.OrgInput{Slug: "acme"}, meta()); !errors.Is(err, identity.ErrSlugTaken) {
		t.Fatalf("update to a taken slug = %v", err)
	}
	if got, err := k.ID.LookupOrg(ctx, "acme"); err != nil || got.ID != o.ID {
		t.Fatalf("LookupOrg slug = %+v, %v", got, err)
	}
	if got, err := k.ID.LookupOrg(ctx, o.ID); err != nil || got.Slug != "acme" {
		t.Fatalf("LookupOrg id = %+v, %v", got, err)
	}
}

func TestOrgDeleteRestorePurge(t *testing.T) {
	k := newOrgKit(t, identity.Config{})
	ana := k.user(t, "ana@example.com")
	o, err := k.ID.CreateOrg(ctx, ana, "Acme", meta())
	if err != nil {
		t.Fatal(err)
	}
	ana = k.relogin(t, "ana@example.com")
	bob := k.user(t, "bob@example.com")
	tok := k.inviteToken(t, ana, o.ID, "bob@example.com", "admin")
	if _, err := k.ID.AcceptInvitation(ctx, bob, tok, meta()); err != nil {
		t.Fatal(err)
	}
	key, err := k.ID.CreateAPIKey(ctx, ana, o.ID, identity.APIKeyInput{Name: "ci", Permissions: []string{"posts.read"}}, meta())
	if err != nil {
		t.Fatal(err)
	}
	pending := k.inviteToken(t, ana, o.ID, "carla@example.com", "member")

	// An admin (no orgs.manage) cannot delete; the owner needs sudo.
	if err := k.ID.DeleteOrg(ctx, bob, o.ID, meta()); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("admin delete = %v", err)
	}
	k.Clock.Advance(time.Hour)
	if err := k.ID.DeleteOrg(ctx, ana, o.ID, meta()); !errors.Is(err, identity.ErrReauthRequired) {
		t.Fatalf("delete without sudo = %v", err)
	}
	ana = k.relogin(t, "ana@example.com")
	if err := k.ID.DeleteOrg(ctx, ana, o.ID, meta()); err != nil {
		t.Fatal(err)
	}
	if k.ev.last(identity.EventOrgDeleted) == nil {
		t.Fatal("no org_deleted event")
	}

	// Gone for everyone: lists, routes, roles, API keys and invitations.
	if list, _ := k.ID.Orgs(ctx, ana); len(list) != 0 {
		t.Fatalf("Orgs after delete = %d", len(list))
	}
	if _, err := k.ID.Org(ctx, bob, o.ID); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("Org after delete = %v", err)
	}
	if roles, _ := k.ID.RolesOf(ctx, bob.AccountID, o.ID); len(roles) != 0 {
		t.Fatalf("roles after delete = %v", roles)
	}
	if _, err := k.ID.AuthenticateAPIKey(ctx, key.Secret); !errors.Is(err, identity.ErrUnauthenticated) {
		t.Fatalf("API key after delete = %v", err)
	}
	if _, err := k.ID.Invitation(ctx, pending); !errors.Is(err, identity.ErrTokenInvalid) {
		t.Fatalf("invitation after delete = %v", err)
	}
	if err := k.ID.DeleteOrg(ctx, ana, o.ID, meta()); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("delete twice = %v", err)
	}

	// Only the former owner sees and restores it.
	if list, err := k.ID.DeletedOrgs(ctx, bob); err != nil || len(list) != 0 {
		t.Fatalf("DeletedOrgs for an admin = %d, %v", len(list), err)
	}
	list, err := k.ID.DeletedOrgs(ctx, ana)
	if err != nil || len(list) != 1 || list[0].ID != o.ID || list[0].RestoreUntil == nil {
		t.Fatalf("DeletedOrgs = %+v, %v", list, err)
	}
	bob = k.relogin(t, "bob@example.com")
	if _, err := k.ID.RestoreOrg(ctx, bob, o.ID, meta()); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("admin restore = %v", err)
	}
	restored, err := k.ID.RestoreOrg(ctx, ana, o.ID, meta())
	if err != nil || restored.DeletedAt != nil {
		t.Fatalf("RestoreOrg = %+v, %v", restored, err)
	}
	if roles, _ := k.ID.RolesOf(ctx, bob.AccountID, o.ID); len(roles) != 1 || roles[0] != "admin" {
		t.Fatalf("roles after restore = %v", roles)
	}
	if _, err := k.ID.AuthenticateAPIKey(ctx, key.Secret); err != nil {
		t.Fatalf("API key after restore = %v", err)
	}
	if k.ev.last(identity.EventOrgRestored) == nil {
		t.Fatal("no org_restored event")
	}

	// Past the window it cannot be restored and the purge removes it.
	ana = k.relogin(t, "ana@example.com")
	if err := k.ID.DeleteOrg(ctx, ana, o.ID, meta()); err != nil {
		t.Fatal(err)
	}
	if n, err := k.ID.PurgeDeletedOrgs(ctx); err != nil || n != 0 {
		t.Fatalf("early purge = %d, %v", n, err)
	}
	k.Clock.Advance(7*24*time.Hour + time.Minute)
	ana = k.relogin(t, "ana@example.com")
	if _, err := k.ID.RestoreOrg(ctx, ana, o.ID, meta()); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("restore past the window = %v", err)
	}
	if n, err := k.ID.PurgeDeletedOrgs(ctx); err != nil || n != 1 {
		t.Fatalf("purge = %d, %v", n, err)
	}
	if _, err := k.ID.LookupOrg(ctx, o.ID); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("after purge = %v", err)
	}
	if k.ev.last(identity.EventOrgPurged) == nil {
		t.Fatal("no org_purged event")
	}
}

func TestOrgLifecycleHTTP(t *testing.T) {
	k := newOrgKit(t, identity.Config{})
	app := nitro.New()
	k.ID.Mount(app, "/auth")
	c := identitytest.NewClient(t, identitytest.Serve(t, app))
	register(t, k.Kit, "ana@example.com")
	cr := login(t, k.Kit, "ana@example.com", identity.KindToken)
	h := []string{"Authorization", "Bearer " + cr.AccessToken}

	r := c.Do("POST", "/auth/orgs", map[string]string{"name": "Acme", "slug": "acme"}, h...)
	if r.Status != http.StatusCreated {
		t.Fatalf("create = %d %s", r.Status, r.Raw)
	}
	org := r.Body["org"].(map[string]any)
	if org["slug"] != "acme" {
		t.Fatalf("org = %v", org)
	}
	id := org["id"].(string)
	cr = login(t, k.Kit, "ana@example.com", identity.KindToken)
	h = []string{"Authorization", "Bearer " + cr.AccessToken}
	if r := c.Do("PATCH", "/auth/orgs/"+id, map[string]string{"slug": "acme-2"}, h...); r.Status != http.StatusOK {
		t.Fatalf("patch = %d %s", r.Status, r.Raw)
	}
	if r := c.Do("DELETE", "/auth/orgs/"+id, nil, h...); r.Status != http.StatusNoContent {
		t.Fatalf("delete = %d %s", r.Status, r.Raw)
	}
	r = c.Do("GET", "/auth/orgs/deleted", nil, h...)
	if r.Status != http.StatusOK || len(r.Body["orgs"].([]any)) != 1 {
		t.Fatalf("deleted = %d %s", r.Status, r.Raw)
	}
	if r := c.Do("POST", "/auth/orgs/"+id+"/restore", nil, h...); r.Status != http.StatusOK {
		t.Fatalf("restore = %d %s", r.Status, r.Raw)
	}
	if r := c.Do("GET", "/auth/orgs/"+id, nil, h...); r.Status != http.StatusOK {
		t.Fatalf("get after restore = %d %s", r.Status, r.Raw)
	}
}
