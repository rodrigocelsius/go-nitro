package webhooks

import (
	"errors"
	"fmt"
	"regexp"
)

// EventType is one kind of event the app publishes.
type EventType struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// Example is a sample payload, shown by GET /event-types and the docs.
	Example any `json:"example,omitempty"`
}

// Event declares an event type: a dotted lower-case name ("invoice.paid").
func Event(name, description string, example any) EventType {
	return EventType{Name: name, Description: description, Example: example}
}

// TestEvent is the type of the message sent by POST /endpoints/:id/test. It
// is always in the catalog.
const TestEvent = "webhook.test"

var eventNameRE = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)

// Catalog is the set of event types the app may publish. Build it with
// Define; New refuses an invalid one, so a typo fails at boot.
type Catalog struct {
	list []EventType
	m    map[string]bool
	errs []error
}

// Define builds the catalog.
func Define(events ...EventType) Catalog {
	c := Catalog{m: map[string]bool{}}
	for _, e := range append([]EventType{Event(TestEvent, "A test message sent from the endpoint's settings", map[string]any{"test": true})}, events...) {
		switch {
		case !eventNameRE.MatchString(e.Name) || len(e.Name) > 100:
			c.errs = append(c.errs, fmt.Errorf("webhooks: invalid event type %q (want dotted lower case, e.g. invoice.paid)", e.Name))
		case c.m[e.Name]:
			c.errs = append(c.errs, fmt.Errorf("webhooks: event type %q declared twice", e.Name))
		default:
			c.m[e.Name] = true
			c.list = append(c.list, e)
		}
	}
	return c
}

// Has reports whether name is declared.
func (c Catalog) Has(name string) bool { return c.m[name] }

// All lists the declared event types, in declaration order (webhook.test first).
func (c Catalog) All() []EventType { return append([]EventType(nil), c.list...) }

// Err reports the declaration errors.
func (c Catalog) Err() error { return errors.Join(c.errs...) }
