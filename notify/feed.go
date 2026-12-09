package notify

import (
	"context"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"time"
)

// FeedPage is one page of a recipient's feed, newest first.
type FeedPage struct {
	Items []*FeedItem `json:"items"`
	// Next continues the listing ("" at the end).
	Next string `json:"next,omitempty"`
}

func encodeCursor(at time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(at.UnixNano(), 10) + "|" + id))
}

func decodeCursor(c string) (time.Time, string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil || len(c) > 200 {
		return time.Time{}, "", invalidInput("cursor: malformed")
	}
	ns, id, ok := strings.Cut(string(raw), "|")
	n, err := strconv.ParseInt(ns, 10, 64)
	if !ok || err != nil || id == "" {
		return time.Time{}, "", invalidInput("cursor: malformed")
	}
	return time.Unix(0, n).UTC(), id, nil
}

// Feed lists a recipient's in-app items (limit 1–100, default 20).
func (n *Notify) Feed(ctx context.Context, tenantID, recipientID string, unreadOnly bool, cursor string, limit int) (*FeedPage, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	q := FeedQuery{TenantID: tenantID, RecipientID: recipientID, UnreadOnly: unreadOnly, Limit: limit + 1}
	if cursor != "" {
		at, id, err := decodeCursor(cursor)
		if err != nil {
			return nil, err
		}
		q.AfterAt, q.AfterID = at, id
	}
	items, err := n.store.FeedItems(ctx, q)
	if err != nil {
		return nil, err
	}
	page := &FeedPage{Items: items}
	if len(items) > limit {
		page.Items = items[:limit]
		last := page.Items[limit-1]
		page.Next = encodeCursor(last.CreatedAt, last.ID)
	}
	if page.Items == nil {
		page.Items = []*FeedItem{}
	}
	return page, nil
}

// UnreadCount counts a recipient's unread items.
func (n *Notify) UnreadCount(ctx context.Context, tenantID, recipientID string) (int, error) {
	return n.store.UnreadCount(ctx, tenantID, recipientID)
}

func notFoundAs(err error) error {
	if errors.Is(err, ErrRecordNotFound) {
		return ErrNotFound
	}
	return err
}

// MarkRead marks one of the recipient's items read (ErrNotFound for
// anyone else's).
func (n *Notify) MarkRead(ctx context.Context, tenantID, recipientID, id string) error {
	if err := n.store.MarkRead(ctx, tenantID, recipientID, id, n.now().UTC()); err != nil {
		return notFoundAs(err)
	}
	n.hub.count(tenantID, recipientID)
	return nil
}

// MarkAllRead marks every item of the recipient read.
func (n *Notify) MarkAllRead(ctx context.Context, tenantID, recipientID string) (int, error) {
	c, err := n.store.MarkAllRead(ctx, tenantID, recipientID, n.now().UTC())
	if err == nil && c > 0 {
		n.hub.count(tenantID, recipientID)
	}
	return c, err
}

// Archive hides one of the recipient's items.
func (n *Notify) Archive(ctx context.Context, tenantID, recipientID, id string) error {
	if err := n.store.ArchiveFeedItem(ctx, tenantID, recipientID, id, n.now().UTC()); err != nil {
		return notFoundAs(err)
	}
	n.hub.count(tenantID, recipientID)
	return nil
}

// ChannelSetting is one channel of a category in a preference screen.
type ChannelSetting struct {
	Channel ChannelName `json:"channel"`
	Enabled bool        `json:"enabled"`
	// Locked settings cannot be turned off (Required types on e-mail and
	// in-app).
	Locked bool `json:"locked"`
}

// CategorySettings is a category with the recipient's choices.
type CategorySettings struct {
	Category string           `json:"category"`
	Required bool             `json:"required"`
	Channels []ChannelSetting `json:"channels"`
}

// userChannel reports whether recipients choose about ch (log, webhook and
// chat belong to the app or the tenant).
func userChannel(ch ChannelName) bool { return ch != Log && ch != Webhook && ch != Chat }

func locked(required bool, ch ChannelName) bool { return required && (ch == Mail || ch == InApp) }

// Preferences lists every category with the recipient's choices (on unless
// turned off).
func (n *Notify) Preferences(ctx context.Context, tenantID, recipientID string) ([]CategorySettings, error) {
	saved, err := n.store.Preferences(ctx, tenantID, recipientID)
	if err != nil {
		return nil, err
	}
	off := map[string]bool{}
	for _, p := range saved {
		if !p.Enabled {
			off[p.Category+"\x00"+string(p.Channel)] = true
		}
	}
	out := []CategorySettings{}
	for _, c := range n.types.Categories() {
		cs := CategorySettings{Category: c.Name, Required: c.Required, Channels: []ChannelSetting{}}
		for _, ch := range c.Channels {
			if !userChannel(ch) {
				continue
			}
			lk := locked(c.Required, ch)
			cs.Channels = append(cs.Channels, ChannelSetting{Channel: ch, Enabled: lk || !off[c.Name+"\x00"+string(ch)], Locked: lk})
		}
		if len(cs.Channels) > 0 {
			out = append(out, cs)
		}
	}
	return out, nil
}

// SetPreferences saves a recipient's choices. Unknown categories or
// channels, and turning off a locked one, are refused.
func (n *Notify) SetPreferences(ctx context.Context, tenantID, recipientID string, prefs []Preference) error {
	if len(prefs) > 200 {
		return invalidInput("preferences: up to 200 rows")
	}
	cats := map[string]CategoryInfo{}
	for _, c := range n.types.Categories() {
		cats[c.Name] = c
	}
	for _, p := range prefs {
		c, ok := cats[p.Category]
		if !ok || !containsChannel(c.Channels, p.Channel) || !userChannel(p.Channel) {
			return invalidInput("preferences: unknown category or channel " + p.Category + "/" + string(p.Channel))
		}
		if !p.Enabled && locked(c.Required, p.Channel) {
			return invalidInput("preferences: " + p.Category + " cannot be turned off on " + string(p.Channel))
		}
	}
	return n.store.SetPreferences(ctx, tenantID, recipientID, prefs)
}

// Unsubscribe turns e-mail off for the token's recipient and category
// (one-click links). It returns the category.
func (n *Notify) Unsubscribe(ctx context.Context, token string) (string, error) {
	tenantID, recipientID, category, err := n.ParseUnsubscribeToken(token)
	if err != nil {
		return "", err
	}
	for _, c := range n.types.Categories() {
		if c.Name != category {
			continue
		}
		if c.Required {
			return "", invalidInput("this category cannot be turned off")
		}
		err := n.store.InTx(ctx, func(ctx context.Context) error {
			if err := n.store.SetPreferences(ctx, tenantID, recipientID, []Preference{{Category: category, Channel: Mail, Enabled: false}}); err != nil {
				return err
			}
			n.emit(ctx, Event{Kind: EventUnsubscribed, TenantID: tenantID, RecipientID: recipientID, Category: category, Channel: Mail})
			return nil
		})
		return category, err
	}
	return "", ErrTokenInvalid
}
