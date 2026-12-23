package main

import (
	"strings"
	"testing"
)

// TestAppClientLifecycle: a mobile or desktop app signs in in token mode,
// works in two organizations, rotates its refresh token, and is cut off
// when the user revokes the device or signs out everywhere.
func TestAppClientLifecycle(t *testing.T) {
	eachEngine(t, func(t *testing.T, engine string) {
		e := newEnv(t, engine, envOpts{})
		app := e.user("ana@example.com") // token mode
		acme := app.newOrg("Acme")
		app.send("POST", "/webhooks/endpoints", map[string]any{"url": "https://hooks.acme.example/in"}).must(t, "acme endpoint")
		globex := app.newOrg("Globex")

		// Multitenant: the token acts in one organization at a time.
		if r := app.send("GET", "/webhooks/endpoints", nil).must(t, "globex list"); strings.Contains(string(r.raw), "acme.example") {
			t.Fatalf("Globex sees Acme's endpoint: %s", r)
		}
		if r := app.send("GET", "/auth/me", nil).must(t, "me"); !strings.Contains(string(r.raw), globex) {
			t.Fatalf("me in Globex: %s", r)
		}
		app.switchTo(acme)
		if r := app.send("GET", "/webhooks/endpoints", nil).must(t, "acme list"); !strings.Contains(string(r.raw), "acme.example") {
			t.Fatalf("Acme lost its endpoint: %s", r)
		}
		// Switching to an organization the user is not in is refused.
		bia := e.user("bia@example.com")
		other := bia.newOrg("Initech")
		if r := app.send("POST", "/auth/tenant", map[string]any{"tenant_id": other}); r.status < 400 || r.status >= 500 {
			t.Fatalf("switch into a foreign org: %s", r)
		}

		// Refresh rotation keeps the device signed in; the old token is spent.
		old := app.refresh
		r := app.send("POST", "/auth/refresh", map[string]any{"refresh_token": old}).must(t, "refresh")
		app.token, app.refresh = r.str("access_token"), r.str("refresh_token")
		if app.refresh == "" || app.refresh == old {
			t.Fatalf("refresh did not rotate: %s", r)
		}
		app.send("GET", "/auth/me", nil).must(t, "me after refresh")

		// A second device; the user revokes the first one from it.
		phone := &client{e: e, email: "ana@example.com", hdr: map[string]string{}}
		phone.login()
		list := phone.send("GET", "/auth/sessions", nil).must(t, "sessions")
		if strings.Count(string(list.raw), `"id"`) < 2 {
			t.Fatalf("sessions: %s", list)
		}
		me := app.send("GET", "/auth/me", nil).must(t, "app me")
		sid, _ := me.obj("session")["id"].(string)
		if sid == "" {
			t.Fatalf("no session id in /auth/me: %s", me)
		}
		phone.send("DELETE", "/auth/sessions/"+sid, nil).must(t, "revoke the app's session")
		if !e.eventually(func() bool { return app.send("GET", "/auth/me", nil).status == 401 }) {
			t.Fatal("the revoked device still works")
		}
		if r := app.send("POST", "/auth/refresh", map[string]any{"refresh_token": app.refresh}); r.status != 401 {
			t.Fatalf("refresh of a revoked session: %s", r)
		}

		// Sign out everywhere ends the other devices too.
		phone.send("POST", "/auth/logout-all", nil).must(t, "logout everywhere")
		if !e.eventually(func() bool { return phone.send("GET", "/auth/me", nil).status == 401 }) {
			t.Fatal("logout-all left the device signed in")
		}
	})
}
