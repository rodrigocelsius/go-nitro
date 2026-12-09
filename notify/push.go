package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sort"
)

// PushSender delivers push messages for one kind of device (notify/fcm,
// notify/webpush). WithPush registers it under the Push channel.
type PushSender interface {
	// Kind names the devices it serves ("fcm", "webpush").
	Kind() string
	// ValidateToken checks a token (or subscription) before it is stored.
	ValidateToken(token string) error
	// Push sends m to one device. ErrDeviceGone (wrapped) removes the
	// device; Permanent errors are not retried.
	Push(ctx context.Context, token string, m *Message) error
}

// ErrDeviceGone reports a token the provider no longer knows (app
// uninstalled, subscription expired): the device is removed.
var ErrDeviceGone = errors.New("notify: device token is no longer valid")

// WithPush delivers the Push channel through these senders, by device kind.
func WithPush(senders ...PushSender) Option {
	return func(n *Notify) {
		pc, _ := n.channels[Push].(*pushChannel)
		if pc == nil {
			pc = &pushChannel{n: n, senders: map[string]PushSender{}}
			n.channels[Push] = pc
		}
		for _, s := range senders {
			pc.senders[s.Kind()] = s
		}
	}
}

var deviceKindRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,19}$`)

// maxDevices per recipient: registering more drops the least recently
// seen.
const maxDevices = 20

func (n *Notify) tokenHash(token string) string {
	m := hmac.New(sha256.New, n.key("device"))
	m.Write([]byte(token))
	return hex.EncodeToString(m.Sum(nil))
}

func (n *Notify) pushSender(kind string) (PushSender, bool) {
	pc, _ := n.channels[Push].(*pushChannel)
	if pc == nil {
		return nil, false
	}
	s, ok := pc.senders[kind]
	return s, ok
}

// RegisterDevice stores a recipient's push token (sealed); registering
// the same token again refreshes it.
func (n *Notify) RegisterDevice(ctx context.Context, tenantID, recipientID, kind, token string) (*Device, error) {
	if recipientID == "" {
		return nil, ErrUnauthenticated
	}
	s, ok := n.pushSender(kind)
	if !deviceKindRE.MatchString(kind) || !ok {
		return nil, invalidInput("kind: no push sender for " + kind)
	}
	if len(token) == 0 || len(token) > 8192 {
		return nil, invalidInput("token: 1 to 8192 bytes")
	}
	if err := s.ValidateToken(token); err != nil {
		return nil, invalidInput("token: " + err.Error())
	}
	now := n.now().UTC()
	id := newID()
	var saved *Device
	err := n.store.InTx(ctx, func(ctx context.Context) error {
		var err error
		saved, err = n.store.SaveDevice(ctx, &Device{ID: id, TenantID: tenantID, RecipientID: recipientID, Kind: kind,
			Token: "", TokenHash: n.tokenHash(token), CreatedAt: now, LastSeenAt: now})
		if err != nil {
			return err
		}
		// Seal with the stored id as associated data (a refreshed row keeps
		// its id).
		saved.Token = n.sealer.seal(token, saved.ID)
		if _, err := n.store.SaveDevice(ctx, saved); err != nil {
			return err
		}
		list, err := n.store.Devices(ctx, tenantID, recipientID)
		if err != nil {
			return err
		}
		for i := maxDevices; i < len(list); i++ {
			if err := n.store.DeleteDevice(ctx, tenantID, recipientID, list[i].ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return saved, nil
}

// Devices lists a recipient's devices (tokens never included).
func (n *Notify) Devices(ctx context.Context, tenantID, recipientID string) ([]*Device, error) {
	list, err := n.store.Devices(ctx, tenantID, recipientID)
	if list == nil {
		list = []*Device{}
	}
	return list, err
}

// UnregisterDevice removes one of the recipient's devices.
func (n *Notify) UnregisterDevice(ctx context.Context, tenantID, recipientID, id string) error {
	return notFoundAs(n.store.DeleteDevice(ctx, tenantID, recipientID, id))
}

// pushChannel fans a message out to the recipient's devices.
type pushChannel struct {
	n       *Notify
	senders map[string]PushSender
}

func (*pushChannel) Name() ChannelName { return Push }

// Deliver succeeds when at least one device took the message, or when the
// recipient has no device left (nothing to retry).
func (c *pushChannel) Deliver(ctx context.Context, m *Message) error {
	nt := m.Notification
	if nt.RecipientID == "" {
		return Permanent(errors.New("push needs a recipient id"))
	}
	devices, err := c.n.store.Devices(ctx, nt.TenantID, nt.RecipientID)
	if err != nil {
		return err
	}
	var errs []error
	sent := 0
	for _, d := range devices {
		s, ok := c.senders[d.Kind]
		if !ok {
			continue
		}
		token, err := c.n.sealer.open(d.Token, d.ID)
		if err != nil {
			errs = append(errs, Permanent(err))
			continue
		}
		err = s.Push(ctx, token, m)
		switch {
		case err == nil:
			sent++
		case errors.Is(err, ErrDeviceGone):
			_ = c.n.store.DeleteDevice(ctx, nt.TenantID, nt.RecipientID, d.ID)
		default:
			errs = append(errs, fmt.Errorf("%s device %s: %w", d.Kind, d.ID, err))
		}
	}
	if sent > 0 {
		return nil
	}
	if len(errs) == 0 {
		return Permanent(errors.New("recipient has no valid push device"))
	}
	err = errors.Join(errs...)
	for _, e := range errs {
		if !IsPermanent(e) {
			return err
		}
	}
	return Permanent(err)
}

// PublicKeyer is implemented by senders whose clients need a public key to
// subscribe (Web Push's VAPID key).
type PublicKeyer interface{ PublicKey() string }

// PushConfig lists what clients need to register devices: the kinds
// accepted and their public keys.
func (n *Notify) PushConfig() map[string]any {
	kinds := []string{}
	keys := map[string]string{}
	if pc, _ := n.channels[Push].(*pushChannel); pc != nil {
		for k, s := range pc.senders {
			kinds = append(kinds, k)
			if pk, ok := s.(PublicKeyer); ok {
				keys[k] = pk.PublicKey()
			}
		}
	}
	sort.Strings(kinds)
	return map[string]any{"kinds": kinds, "public_keys": keys}
}
