package webhooks

import (
	"context"
	"errors"
	"slices"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/safehttp"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/signature"
)

// EndpointInput describes a new endpoint.
type EndpointInput struct {
	URL         string
	Description string
	// EventTypes it receives; empty means every type.
	EventTypes []string
	// Format of the deliveries (WithFormat); empty: Standard Webhooks.
	Format string
}

// EndpointPatch changes an endpoint; nil fields stay.
type EndpointPatch struct {
	URL         *string
	Description *string
	EventTypes  *[]string
	Format      *string
}

// NewEndpoint is a created endpoint and its signing secret, shown once.
type NewEndpoint struct {
	*Endpoint
	Secret string `json:"secret"`
}

const maxEventFilters = 100

func (w *Webhooks) checkURL(raw string) (string, error) {
	u, err := safehttp.ValidateURL(raw, w.urlOpts)
	if err != nil {
		if errors.Is(err, safehttp.ErrBlockedAddress) {
			return "", invalidInput("url: the address is not reachable from the public internet")
		}
		if w.cfg.Development {
			return "", invalidInput("url: must be an http(s) URL without user info or fragment")
		}
		return "", invalidInput("url: must be an https URL without user info or fragment")
	}
	return u.String(), nil
}

func checkDescription(s string) (string, error) {
	if utf8.RuneCountInString(s) > 500 || !utf8.ValidString(s) {
		return "", invalidInput("description: up to 500 characters")
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return "", invalidInput("description: control characters are not allowed")
		}
	}
	return s, nil
}

func (w *Webhooks) checkTypes(types []string) ([]string, error) {
	out := slices.Compact(slices.Sorted(slices.Values(types)))
	if len(out) > maxEventFilters {
		return nil, invalidInput("event_types: up to 100")
	}
	for _, t := range out {
		if !w.catalog.Has(t) {
			return nil, &Error{Status: ErrUnknownEventType.Status, Code: ErrUnknownEventType.Code, Message: "unknown event type " + t}
		}
	}
	if out == nil {
		out = []string{}
	}
	return out, nil
}

// CreateEndpoint registers an endpoint for tenantID and returns its secret,
// which is not shown again (RotateSecret makes a new one).
func (w *Webhooks) CreateEndpoint(ctx context.Context, tenantID string, in EndpointInput) (*NewEndpoint, error) {
	u, err := w.checkURL(in.URL)
	if err != nil {
		return nil, err
	}
	desc, err := checkDescription(in.Description)
	if err != nil {
		return nil, err
	}
	types, err := w.checkTypes(in.EventTypes)
	if err != nil {
		return nil, err
	}
	format, err := w.checkFormat(in.Format)
	if err != nil {
		return nil, err
	}
	now := w.now().UTC()
	secret := signature.NewSecret()
	e := &Endpoint{ID: newID(), TenantID: tenantID, URL: u, Description: desc, EventTypes: types, Format: format,
		Status: EndpointActive, CreatedAt: now, UpdatedAt: now}
	e.Secret = w.seal.seal(secret, e.ID)
	err = w.store.InTx(ctx, func(ctx context.Context) error {
		list, err := w.store.Endpoints(ctx, tenantID)
		if err != nil {
			return err
		}
		if len(list) >= w.cfg.MaxEndpoints {
			return ErrEndpointLimit
		}
		if err := w.store.CreateEndpoint(ctx, e); err != nil {
			return err
		}
		w.emit(ctx, Notice{Kind: EventEndpointCreated, TenantID: tenantID, EndpointID: e.ID})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &NewEndpoint{Endpoint: e, Secret: secret}, nil
}

// Endpoint returns one of tenantID's endpoints (ErrNotFound for others').
func (w *Webhooks) Endpoint(ctx context.Context, tenantID, id string) (*Endpoint, error) {
	e, err := w.store.EndpointByID(ctx, id)
	if errors.Is(err, ErrRecordNotFound) || (err == nil && e.TenantID != tenantID) {
		return nil, ErrNotFound
	}
	return e, err
}

// Endpoints lists tenantID's endpoints, oldest first.
func (w *Webhooks) Endpoints(ctx context.Context, tenantID string) ([]*Endpoint, error) {
	list, err := w.store.Endpoints(ctx, tenantID)
	if list == nil && err == nil {
		list = []*Endpoint{}
	}
	return list, err
}

// UpdateEndpoint changes the URL, description or event filter.
func (w *Webhooks) UpdateEndpoint(ctx context.Context, tenantID, id string, p EndpointPatch) (*Endpoint, error) {
	var out *Endpoint
	err := w.store.InTx(ctx, func(ctx context.Context) error {
		e, err := w.Endpoint(ctx, tenantID, id)
		if err != nil {
			return err
		}
		if p.URL != nil {
			if e.URL, err = w.checkURL(*p.URL); err != nil {
				return err
			}
		}
		if p.Description != nil {
			if e.Description, err = checkDescription(*p.Description); err != nil {
				return err
			}
		}
		if p.EventTypes != nil {
			if e.EventTypes, err = w.checkTypes(*p.EventTypes); err != nil {
				return err
			}
		}
		if p.Format != nil {
			if e.Format, err = w.checkFormat(*p.Format); err != nil {
				return err
			}
		}
		e.UpdatedAt = w.now().UTC()
		if err := w.store.UpdateEndpoint(ctx, e); err != nil {
			return err
		}
		w.emit(ctx, Notice{Kind: EventEndpointUpdated, TenantID: tenantID, EndpointID: id})
		out = e
		return nil
	})
	return out, err
}

// DeleteEndpoint removes an endpoint with its deliveries and attempts.
func (w *Webhooks) DeleteEndpoint(ctx context.Context, tenantID, id string) error {
	return w.store.InTx(ctx, func(ctx context.Context) error {
		if _, err := w.Endpoint(ctx, tenantID, id); err != nil {
			return err
		}
		if err := w.store.DeleteEndpoint(ctx, id); err != nil {
			return err
		}
		w.breaker.success(id)
		w.emit(ctx, Notice{Kind: EventEndpointDeleted, TenantID: tenantID, EndpointID: id})
		return nil
	})
}

// RotateSecret gives the endpoint a new secret, returned once. The previous
// one keeps signing (a second signature) for Config.RotationOverlap, so the
// receiver can switch without losing messages.
func (w *Webhooks) RotateSecret(ctx context.Context, tenantID, id string) (string, error) {
	secret := signature.NewSecret()
	err := w.store.InTx(ctx, func(ctx context.Context) error {
		e, err := w.Endpoint(ctx, tenantID, id)
		if err != nil {
			return err
		}
		now := w.now().UTC()
		until := now.Add(w.cfg.RotationOverlap)
		e.PrevSecret, e.PrevUntil = e.Secret, &until
		e.Secret = w.seal.seal(secret, e.ID)
		e.UpdatedAt = now
		if err := w.store.UpdateEndpoint(ctx, e); err != nil {
			return err
		}
		w.emit(ctx, Notice{Kind: EventSecretRotated, TenantID: tenantID, EndpointID: id})
		return nil
	})
	if err != nil {
		return "", err
	}
	return secret, nil
}

// EnableEndpoint reactivates a disabled endpoint. Messages that failed
// meanwhile are not resent: use Recover.
func (w *Webhooks) EnableEndpoint(ctx context.Context, tenantID, id string) (*Endpoint, error) {
	var out *Endpoint
	err := w.store.InTx(ctx, func(ctx context.Context) error {
		e, err := w.Endpoint(ctx, tenantID, id)
		if err != nil {
			return err
		}
		if e.Status == EndpointActive {
			out = e
			return nil
		}
		e.Status, e.DisabledReason, e.FailingSince, e.UpdatedAt = EndpointActive, "", nil, w.now().UTC()
		if err := w.store.UpdateEndpoint(ctx, e); err != nil {
			return err
		}
		w.breaker.success(id)
		w.emit(ctx, Notice{Kind: EventEndpointEnabled, TenantID: tenantID, EndpointID: id})
		out = e
		return nil
	})
	return out, err
}

// DisableEndpoint stops deliveries to an endpoint (reason "manual").
func (w *Webhooks) DisableEndpoint(ctx context.Context, tenantID, id string) error {
	return w.store.InTx(ctx, func(ctx context.Context) error {
		if _, err := w.Endpoint(ctx, tenantID, id); err != nil {
			return err
		}
		ok, err := w.store.DisableEndpoint(ctx, id, "manual", w.now().UTC())
		if err != nil {
			return err
		}
		if ok {
			w.emit(ctx, Notice{Kind: EventEndpointDisabled, TenantID: tenantID, EndpointID: id, Reason: "manual"})
		}
		return nil
	})
}

// signingKeys opens the endpoint's current secret and, during a rotation,
// the previous one.
func (w *Webhooks) signingKeys(e *Endpoint, now time.Time) ([][]byte, error) {
	cur, err := w.seal.open(e.Secret, e.ID)
	if err != nil {
		return nil, err
	}
	k, err := signature.ParseSecret(cur)
	if err != nil {
		return nil, err
	}
	keys := [][]byte{k}
	if e.PrevSecret != "" && e.PrevUntil != nil && now.Before(*e.PrevUntil) {
		if prev, err := w.seal.open(e.PrevSecret, e.ID); err == nil {
			if pk, err := signature.ParseSecret(prev); err == nil {
				keys = append(keys, pk)
			}
		}
	}
	return keys, nil
}
