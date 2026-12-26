package webhooks

import (
	"context"
	"errors"
	"fmt"
	"regexp"
)

// Format is another shape for deliveries, for a receiver written for another
// provider. Endpoints choose it by name (EndpointInput.Format); without one
// they get the Standard Webhooks envelope.
type Format struct {
	// Body renders a message. An error is a failed attempt, retried on schedule.
	Body func(ctx context.Context, m *Message) ([]byte, error)
	// Events says which types have a place in the format; the others are not
	// sent to the endpoint. Nil: all.
	Events func(eventType string) bool
	// HeaderPrefix repeats the id, timestamp and signature headers under
	// another name: "svix" sends svix-id, svix-timestamp and svix-signature
	// next to webhook-id and the others.
	HeaderPrefix string
}

var formatNameRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// WithFormat declares a format endpoints may choose. A format in use must
// stay declared: deliveries of an endpoint whose format is unknown wait.
func WithFormat(name string, f Format) Option {
	return func(w *Webhooks) {
		if !formatNameRE.MatchString(name) || f.Body == nil || (f.HeaderPrefix != "" && !formatNameRE.MatchString(f.HeaderPrefix)) {
			w.optErr = errors.Join(w.optErr, fmt.Errorf("webhooks: invalid format %q (name, Body and HeaderPrefix)", name))
			return
		}
		if w.formats == nil {
			w.formats = map[string]Format{}
		}
		w.formats[name] = f
	}
}

func (w *Webhooks) checkFormat(name string) (string, error) {
	if _, ok := w.formats[name]; !ok && name != "" {
		return "", invalidInput("format: unknown format")
	}
	return name, nil
}

// wants reports whether a message of eventType goes to e.
func (w *Webhooks) wants(e *Endpoint, eventType string) bool {
	if !e.Subscribed(eventType) {
		return false
	}
	f, ok := w.formats[e.Format]
	return !ok || f.Events == nil || f.Events(eventType)
}

var errUnknownFormat = errors.New("webhooks: the endpoint's format is not declared")

// render is the body e receives, and the prefix its headers repeat under.
func (w *Webhooks) render(ctx context.Context, e *Endpoint, m *Message) (body []byte, prefix string, err error) {
	// The test message is about the connection: every format gets the envelope.
	if e.Format == "" || m.EventType == TestEvent {
		return envelope(m), w.formats[e.Format].HeaderPrefix, nil
	}
	f, ok := w.formats[e.Format]
	if !ok {
		return nil, "", errUnknownFormat
	}
	body, err = f.Body(ctx, m)
	return body, f.HeaderPrefix, err
}
