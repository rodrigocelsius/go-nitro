package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/safehttp"
)

// Chat services a target can post to.
const (
	ChatSlack   = "slack"
	ChatDiscord = "discord"
	ChatTeams   = "teams"
	ChatGoogle  = "gchat"
)

// chatHosts are where each service's incoming webhooks live.
var chatHosts = map[string]func(u *url.URL) bool{
	ChatSlack: func(u *url.URL) bool {
		return u.Hostname() == "hooks.slack.com" && (strings.HasPrefix(u.Path, "/services/") || strings.HasPrefix(u.Path, "/workflows/") || strings.HasPrefix(u.Path, "/triggers/"))
	},
	ChatDiscord: func(u *url.URL) bool {
		h := u.Hostname()
		return (h == "discord.com" || h == "discordapp.com" || h == "ptb.discord.com" || h == "canary.discord.com") && strings.HasPrefix(u.Path, "/api/webhooks/")
	},
	ChatTeams: func(u *url.URL) bool {
		h := u.Hostname()
		return strings.HasSuffix(h, ".webhook.office.com") || strings.HasSuffix(h, ".logic.azure.com") || strings.HasSuffix(h, ".environment.api.powerplatform.com")
	},
	ChatGoogle: func(u *url.URL) bool {
		return u.Hostname() == "chat.googleapis.com" && strings.HasPrefix(u.Path, "/v1/spaces/")
	},
}

func (n *Notify) safeOptions() safehttp.Options {
	return safehttp.Options{Timeout: n.cfg.Timeout, AllowHTTP: n.cfg.Development, AllowPrivate: n.cfg.Development}
}

// validateChatURL checks a target URL: the service's own host (any https
// host in Development), and no private address.
func (n *Notify) validateChatURL(kind, raw string) error {
	match, ok := chatHosts[kind]
	if !ok {
		return invalidInput("kind: slack, discord, teams or gchat")
	}
	u, err := safehttp.ValidateURL(raw, n.safeOptions())
	if err != nil {
		return invalidInput("url: " + err.Error())
	}
	if !n.cfg.Development && (u.Scheme != "https" || u.Port() != "" || !match(u)) {
		return invalidInput("url: not an incoming-webhook URL of " + kind)
	}
	return nil
}

// ChatTargetInput creates a chat target.
type ChatTargetInput struct {
	Kind        string   `json:"kind"`
	URL         string   `json:"url"`
	Description string   `json:"description"`
	Categories  []string `json:"categories"`
}

// ChatTargetView is a target as the API shows it: the URL masked.
type ChatTargetView struct {
	*ChatTarget
	URL string `json:"url"`
}

func maskURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "…"
	}
	// The path and query are the credential: only the host is shown.
	return u.Scheme + "://" + u.Host + "/…"
}

const maxChatTargets = 20

// CreateChatTarget adds a tenant's chat target; the URL is sealed at rest.
func (n *Notify) CreateChatTarget(ctx context.Context, tenantID string, in ChatTargetInput) (*ChatTargetView, error) {
	if err := n.validateChatURL(in.Kind, in.URL); err != nil {
		return nil, err
	}
	if !validText(in.Description, 200) {
		return nil, invalidInput("description: up to 200 characters, one line")
	}
	known := map[string]bool{}
	for _, c := range n.types.Categories() {
		known[c.Name] = true
	}
	cats := []string{}
	for _, c := range in.Categories {
		if !known[c] {
			return nil, invalidInput("categories: unknown category " + c)
		}
		if !containsString(cats, c) {
			cats = append(cats, c)
		}
	}
	list, err := n.store.ChatTargets(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	if len(list) >= maxChatTargets {
		return nil, invalidInput("at most 20 chat targets per tenant")
	}
	id := newID()
	t := &ChatTarget{ID: id, TenantID: tenantID, Kind: in.Kind, URL: n.sealer.seal(in.URL, id), Description: in.Description,
		Categories: cats, CreatedAt: n.now().UTC()}
	if err := n.store.CreateChatTarget(ctx, t); err != nil {
		return nil, err
	}
	return &ChatTargetView{ChatTarget: t, URL: maskURL(in.URL)}, nil
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// ChatTargets lists a tenant's targets, URLs masked.
func (n *Notify) ChatTargets(ctx context.Context, tenantID string) ([]*ChatTargetView, error) {
	list, err := n.store.ChatTargets(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	out := make([]*ChatTargetView, 0, len(list))
	for _, t := range list {
		masked := "…"
		if raw, err := n.sealer.open(t.URL, t.ID); err == nil {
			masked = maskURL(raw)
		}
		out = append(out, &ChatTargetView{ChatTarget: t, URL: masked})
	}
	return out, nil
}

// DeleteChatTarget removes one of the tenant's targets.
func (n *Notify) DeleteChatTarget(ctx context.Context, tenantID, id string) error {
	return notFoundAs(n.store.DeleteChatTarget(ctx, tenantID, id))
}

// chatChannel posts to the tenant's chat targets that follow the
// category (no categories = all).
type chatChannel struct {
	n      *Notify
	client *http.Client
}

func (chatChannel) Name() ChannelName { return Chat }

func chatPayload(kind, text string) any {
	switch kind {
	case ChatDiscord:
		if len(text) > 2000 {
			text = clip(text, 1990)
		}
		return map[string]any{"content": text, "allowed_mentions": map[string]any{"parse": []string{}}}
	case ChatTeams:
		return map[string]any{"type": "message", "attachments": []any{map[string]any{
			"contentType": "application/vnd.microsoft.card.adaptive",
			"content": map[string]any{"type": "AdaptiveCard", "$schema": "http://adaptivecards.io/schemas/adaptive-card.json", "version": "1.4",
				"body": []any{map[string]any{"type": "TextBlock", "text": text, "wrap": true}}},
		}}}
	}
	return map[string]any{"text": text}
}

// Deliver posts to every matching target; any failure retries the
// delivery (targets that already got it may get it again).
func (c *chatChannel) Deliver(ctx context.Context, m *Message) error {
	targets, err := c.n.store.ChatTargets(ctx, m.Notification.TenantID)
	if err != nil {
		return err
	}
	text := m.Body
	if text == "" {
		text = m.Text
	}
	if m.URL != "" && !strings.Contains(text, m.URL) {
		text += "\n" + m.URL
	}
	var errs []error
	for _, t := range targets {
		if len(t.Categories) > 0 && !containsString(t.Categories, m.Category) {
			continue
		}
		raw, err := c.n.sealer.open(t.URL, t.ID)
		if err != nil {
			errs = append(errs, Permanent(err))
			continue
		}
		if err := c.post(ctx, raw, chatPayload(t.Kind, text)); err != nil {
			errs = append(errs, fmt.Errorf("%s target %s: %w", t.Kind, t.ID, err))
		}
	}
	if len(errs) == 0 {
		return nil
	}
	err = errors.Join(errs...)
	permanent := true
	for _, e := range errs {
		permanent = permanent && IsPermanent(e)
	}
	if permanent {
		return Permanent(err)
	}
	return err
}

func (c *chatChannel) post(ctx context.Context, rawURL string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return Permanent(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(body))
	if err != nil {
		return Permanent(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "nitro-notify/2")
	resp, err := c.client.Do(req)
	if err != nil {
		// *url.Error quotes the URL, whose path is the target's secret.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		if errors.Is(err, safehttp.ErrBlockedAddress) {
			return Permanent(err)
		}
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 || resp.StatusCode == http.StatusRequestTimeout:
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return Permanent(fmt.Errorf("HTTP %d", resp.StatusCode))
}

// Resend delivers one of the tenant's deliveries again.
func (n *Notify) Resend(ctx context.Context, tenantID, deliveryID string) (*Delivery, error) {
	d, err := n.store.DeliveryByID(ctx, deliveryID)
	if err != nil || d.TenantID != tenantID {
		return nil, ErrNotFound
	}
	if d.Status == DeliveryPending {
		return nil, invalidInput("the delivery is still pending")
	}
	if d.Channel == InApp {
		return nil, invalidInput("in-app deliveries are not resent")
	}
	if err := n.store.Requeue(ctx, d.ID, n.now().UTC()); err != nil {
		return nil, err
	}
	n.notify()
	return n.store.DeliveryByID(ctx, d.ID)
}

// DeliveryPage is a page of a tenant's deliveries, newest first.
type DeliveryPage struct {
	Deliveries []*Delivery `json:"deliveries"`
	Next       string      `json:"next,omitempty"`
}

// Deliveries lists a tenant's deliveries (q.TenantID is set by the
// caller; limit 1–100, default 50).
func (n *Notify) Deliveries(ctx context.Context, q DeliveryQuery, cursor string) (*DeliveryPage, error) {
	if q.Limit <= 0 {
		q.Limit = 50
	}
	if q.Limit > 100 {
		q.Limit = 100
	}
	limit := q.Limit
	q.Limit++
	if cursor != "" {
		at, id, err := decodeCursor(cursor)
		if err != nil {
			return nil, err
		}
		q.AfterAt, q.AfterID = at, id
	}
	list, err := n.store.ListDeliveries(ctx, q)
	if err != nil {
		return nil, err
	}
	page := &DeliveryPage{Deliveries: list}
	if len(list) > limit {
		page.Deliveries = list[:limit]
		last := page.Deliveries[limit-1]
		page.Next = encodeCursor(last.CreatedAt, last.ID)
	}
	if page.Deliveries == nil {
		page.Deliveries = []*Delivery{}
	}
	return page, nil
}
