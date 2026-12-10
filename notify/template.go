package notify

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	htmltemplate "html/template"
	"io/fs"
	"math"
	"net/url"
	"path"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"text/template"
	"time"
)

// TypeOption configures a notification type.
type TypeOption func(*TypeDef)

// TypeDef is a declared notification type. Build it with Type.
type TypeDef struct {
	Name     string
	Category string
	Channels []ChannelName
	// Required types ignore the recipient's e-mail opt-outs (security,
	// transactional messages) and carry no unsubscribe link.
	Required bool
	// Digest folds the deliveries of the same recipient within the window
	// into one message on external channels.
	Digest time.Duration
	// Sensitive types hold secrets in their data (sign-in links, reset
	// tokens): it is sealed at rest with Config.Secret (AES-256-GCM) and
	// opened only to render a delivery. They cannot go to the feed.
	Sensitive bool
	// Sample is example data: templates are run against it at boot, and
	// Send's data is decoded into its type for rendering.
	Sample any

	locales map[string]*localeTemplates // "" = the default (root) templates
}

// Type declares a notification type: a dotted lower-case name
// ("invoice.paid"), a category (default: the name's first part) and its
// channels.
func Type(name string, opts ...TypeOption) TypeDef {
	t := TypeDef{Name: name}
	for _, o := range opts {
		o(&t)
	}
	if t.Category == "" {
		t.Category, _, _ = strings.Cut(name, ".")
	}
	return t
}

// Category groups types for preferences ("billing", "social").
func Category(c string) TypeOption { return func(t *TypeDef) { t.Category = c } }

// Channels lists where the type is delivered.
func Channels(cs ...ChannelName) TypeOption {
	return func(t *TypeDef) { t.Channels = append(t.Channels, cs...) }
}

// Required makes the type impossible to turn off by e-mail (security,
// transactional).
func Required() TypeOption { return func(t *TypeDef) { t.Required = true } }

// Sensitive seals the type's data at rest: for messages carrying secrets
// (identity's verification and reset links). A database dump without
// NOTIFY_SECRET then reveals none of it. Not with InApp.
func Sensitive() TypeOption { return func(t *TypeDef) { t.Sensitive = true } }

// Digest folds a recipient's deliveries within window into one message.
func Digest(window time.Duration) TypeOption { return func(t *TypeDef) { t.Digest = window } }

// Sample gives example data (a value of the type Send receives).
func Sample(v any) TypeOption { return func(t *TypeDef) { t.Sample = v } }

// Types is the catalog of notification types. Define builds it; New
// refuses one with errors, so a missing or broken template fails at boot.
type Types struct {
	list []*TypeDef
	m    map[string]*TypeDef
	errs []error
}

var (
	typeNameRE = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)
	wordRE     = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	localeRE   = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8})*$`)
)

// templateParts lists the files each channel needs ("" = none);
// optional ones end in "?".
var templateParts = map[ChannelName][]string{
	Mail:     {"mail.subject.txt", "mail.txt", "mail.html?"},
	InApp:    {"inapp.txt"},
	Chat:     {"chat.txt"},
	SMS:      {"sms.txt"},
	Push:     {"push.txt"},
	WhatsApp: {"whatsapp.txt"},
	Log:      {},
	Webhook:  {},
}

// Define builds the catalog from types and their templates in fsys: one
// directory per type with a file per channel part (mail.subject.txt,
// mail.txt, mail.html, inapp.txt, chat.txt, sms.txt, push.txt,
// whatsapp.txt; url.txt for the link), and subdirectories per locale
// (pt-BR/, es/) overriding any of them. A top-level templates/ directory
// is entered. inapp.txt and push.txt: the first line is the title, the
// rest the body.
func Define(fsys fs.FS, types ...TypeDef) Types {
	c := Types{m: map[string]*TypeDef{}}
	if fsys != nil {
		if st, err := fs.Stat(fsys, "templates"); err == nil && st.IsDir() {
			fsys, _ = fs.Sub(fsys, "templates")
		}
	}
	for i := range types {
		t := types[i]
		if err := c.add(fsys, &t); err != nil {
			c.errs = append(c.errs, err)
			continue
		}
		c.m[t.Name] = &t
		c.list = append(c.list, &t)
	}
	return c
}

func (c *Types) add(fsys fs.FS, t *TypeDef) error {
	switch {
	case !typeNameRE.MatchString(t.Name) || len(t.Name) > 100:
		return fmt.Errorf("notify: invalid type name %q (want dotted lower case, e.g. invoice.paid)", t.Name)
	case c.m[t.Name] != nil:
		return fmt.Errorf("notify: type %q declared twice", t.Name)
	case !wordRE.MatchString(t.Category):
		return fmt.Errorf("notify: %s: invalid category %q", t.Name, t.Category)
	case len(t.Channels) == 0:
		return fmt.Errorf("notify: %s: no channels", t.Name)
	case t.Digest < 0:
		return fmt.Errorf("notify: %s: negative digest window", t.Name)
	}
	if t.Sensitive && (containsChannel(t.Channels, InApp) || t.Digest > 0) {
		return fmt.Errorf("notify: %s: a Sensitive type has no InApp channel and no digest", t.Name)
	}
	seen := map[ChannelName]bool{}
	for _, ch := range t.Channels {
		if seen[ch] {
			return fmt.Errorf("notify: %s: channel %s twice", t.Name, ch)
		}
		seen[ch] = true
	}
	if fsys == nil {
		fsys = emptyFS{}
	}
	locales, err := loadLocales(fsys, t)
	if err != nil {
		return err
	}
	t.locales = locales
	return t.check()
}

// Err reports the declaration errors (also returned by New).
func (c Types) Err() error { return errors.Join(c.errs...) }

// Has reports whether name is declared.
func (c Types) Has(name string) bool { return c.m[name] != nil }

// Get returns a declared type.
func (c Types) Get(name string) (*TypeDef, bool) {
	t, ok := c.m[name]
	return t, ok
}

// All lists the declared types in order.
func (c Types) All() []*TypeDef { return append([]*TypeDef(nil), c.list...) }

// CategoryInfo describes a category for preference screens.
type CategoryInfo struct {
	Name     string        `json:"category"`
	Channels []ChannelName `json:"channels"`
	// Required categories cannot be turned off by e-mail.
	Required bool `json:"required"`
}

// Categories lists the categories, their channels and whether any type of
// theirs is Required.
func (c Types) Categories() []CategoryInfo {
	var out []CategoryInfo
	idx := map[string]int{}
	for _, t := range c.list {
		i, ok := idx[t.Category]
		if !ok {
			i = len(out)
			idx[t.Category] = i
			out = append(out, CategoryInfo{Name: t.Category})
		}
		out[i].Required = out[i].Required || t.Required
		for _, ch := range t.Channels {
			if !containsChannel(out[i].Channels, ch) {
				out[i].Channels = append(out[i].Channels, ch)
			}
		}
	}
	return out
}

func containsChannel(list []ChannelName, c ChannelName) bool {
	for _, x := range list {
		if x == c {
			return true
		}
	}
	return false
}

type emptyFS struct{}

func (emptyFS) Open(string) (fs.File, error) { return nil, fs.ErrNotExist }

// localeTemplates are the parsed files of one locale directory, twice:
// [0] with "." and [1] with "," as the decimal separator of money/date,
// chosen by the locale being rendered (not the directory's).
type localeTemplates struct {
	text map[string][2]*template.Template     // by file name
	html map[string][2]*htmltemplate.Template // mail.html
}

func loadLocales(fsys fs.FS, t *TypeDef) (map[string]*localeTemplates, error) {
	out := map[string]*localeTemplates{}
	root := t.Name
	entries, err := fs.ReadDir(fsys, root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("notify: %s: %w", t.Name, err)
	}
	dirs := map[string]string{"": root}
	for _, e := range entries {
		if e.IsDir() {
			if !localeRE.MatchString(e.Name()) {
				return nil, fmt.Errorf("notify: %s: %q is not a locale directory", t.Name, e.Name())
			}
			dirs[e.Name()] = path.Join(root, e.Name())
		}
	}
	for locale, dir := range dirs {
		lt := &localeTemplates{text: map[string][2]*template.Template{}, html: map[string][2]*htmltemplate.Template{}}
		files, _ := fs.ReadDir(fsys, dir)
		for _, f := range files {
			if f.IsDir() {
				continue
			}
			name := f.Name()
			if !knownFile(name) {
				return nil, fmt.Errorf("notify: %s: unknown template file %s", t.Name, path.Join(dir, name))
			}
			raw, err := fs.ReadFile(fsys, path.Join(dir, name))
			if err != nil {
				return nil, err
			}
			for i, comma := range []bool{false, true} {
				fm := funcs(comma)
				if strings.HasSuffix(name, ".html") {
					h, err := htmltemplate.New(name).Option("missingkey=error").Funcs(htmltemplate.FuncMap(fm)).Parse(string(raw))
					if err != nil {
						return nil, fmt.Errorf("notify: %s: %w", t.Name, err)
					}
					pair := lt.html[name]
					pair[i] = h
					lt.html[name] = pair
					continue
				}
				x, err := template.New(name).Option("missingkey=error").Funcs(fm).Parse(string(raw))
				if err != nil {
					return nil, fmt.Errorf("notify: %s: %w", t.Name, err)
				}
				pair := lt.text[name]
				pair[i] = x
				lt.text[name] = pair
			}
		}
		out[locale] = lt
	}
	return out, nil
}

func knownFile(name string) bool {
	if name == "url.txt" {
		return true
	}
	for _, parts := range templateParts {
		for _, p := range parts {
			if strings.TrimSuffix(p, "?") == name {
				return true
			}
		}
	}
	return false
}

// check requires the default templates of every channel and runs every
// template against the sample.
func (t *TypeDef) check() error {
	root := t.locales[""]
	for _, ch := range t.Channels {
		parts, ok := templateParts[ch]
		if !ok {
			continue // a custom channel: renders the mail and short forms it finds
		}
		for _, p := range parts {
			if strings.HasSuffix(p, "?") {
				continue
			}
			if _, ok := root.text[p]; !ok {
				return fmt.Errorf("notify: %s: missing template %s/%s for channel %s", t.Name, t.Name, p, ch)
			}
		}
	}
	if t.Sample == nil {
		return nil
	}
	v := View{Data: t.Sample, Items: []any{t.Sample}, Recipient: Recipient{ID: "rcpt_1", Name: "Ana", Email: "ana@example.com"},
		AppURL: "https://app.example.com", Unsubscribe: "https://app.example.com/unsubscribe"}
	for locale, lt := range t.locales {
		v.Locale = locale
		for name, x := range lt.text {
			if err := x[0].Execute(new(bytes.Buffer), v); err != nil {
				return fmt.Errorf("notify: %s: template %s (locale %q) with the sample: %w", t.Name, name, locale, err)
			}
		}
		for name, h := range lt.html {
			if err := h[0].Execute(new(bytes.Buffer), v); err != nil {
				return fmt.Errorf("notify: %s: template %s (locale %q) with the sample: %w", t.Name, name, locale, err)
			}
		}
	}
	return nil
}

// View is what templates see: {{.Data.Number}}, {{.Recipient.Name}},
// {{range .Items}} in digests, {{.Link "/invoices" .Data.ID}}. Functions:
// money (minor units), date, url (one escaped path segment).
type View struct {
	Data      any
	Recipient Recipient
	// Items are the data of every notification of a digest (one item
	// otherwise).
	Items       []any
	Locale      string
	AppURL      string
	Unsubscribe string
}

// Link joins AppURL and the parts, escaping each part after the first.
func (v View) Link(parts ...any) string {
	var b strings.Builder
	b.WriteString(v.AppURL)
	for i, p := range parts {
		s := fmt.Sprint(p)
		if i == 0 {
			if !strings.HasPrefix(s, "/") {
				b.WriteByte('/')
			}
			b.WriteString(s)
			continue
		}
		if !strings.HasSuffix(b.String(), "/") {
			b.WriteByte('/')
		}
		b.WriteString(url.PathEscape(s))
	}
	return b.String()
}

// funcs are the template functions; comma selects "," as the decimal
// separator and day-first dates.
func funcs(comma bool) template.FuncMap {
	return template.FuncMap{
		// money formats minor units: money 4200 "BRL" → "BRL 42.00" ("42,00" in pt, de, es, fr…).
		"money": func(amount any, currency string) (string, error) {
			n, err := toInt64(amount)
			if err != nil {
				return "", err
			}
			sign := ""
			if n < 0 {
				sign, n = "-", -n
			}
			sep := "."
			if comma {
				sep = ","
			}
			return fmt.Sprintf("%s %s%d%s%02d", strings.ToUpper(currency), sign, n/100, sep, n%100), nil
		},
		// url escapes one path segment: {{.AppURL}}/files/{{url .Data.Name}}.
		"url": url.PathEscape,
		// date formats a time: date .Data.At ("2006-01-02" or "02/01/2006"
		// by locale), or date .Data.At "Jan 2, 2006".
		"date": func(t time.Time, layout ...string) string {
			l := "2006-01-02"
			if comma {
				l = "02/01/2006"
			}
			if len(layout) > 0 {
				l = layout[0]
			}
			return t.Format(l)
		},
	}
}

func commaLocale(locale string) bool {
	base, _, _ := strings.Cut(strings.ToLower(locale), "-")
	switch base {
	case "pt", "es", "fr", "de", "it", "nl", "ru", "tr", "pl", "id":
		return true
	}
	return false
}

func toInt64(v any) (int64, error) {
	switch n := v.(type) {
	case int:
		return int64(n), nil
	case int64:
		return n, nil
	case int32:
		return int64(n), nil
	case uint:
		return toInt64(uint64(n))
	case uint64:
		if n > math.MaxInt64 {
			return 0, errors.New("money: amount out of range")
		}
		return int64(n), nil
	case float64:
		// Within ±2^63 (NaN fails both comparisons).
		if !(n >= -9.223372036854775e18 && n <= 9.223372036854775e18) {
			return 0, errors.New("money: amount out of range")
		}
		return int64(n), nil
	case json.Number:
		return n.Int64()
	case string:
		return strconv.ParseInt(n, 10, 64)
	}
	return 0, fmt.Errorf("money: %T is not an amount", v)
}

// localeChain is the lookup order: pt-BR → pt → "" (the root templates).
func localeChain(locale string) []string {
	var out []string
	if locale != "" {
		out = append(out, locale)
		if base, _, ok := strings.Cut(locale, "-"); ok {
			out = append(out, base)
		}
	}
	return append(out, "")
}

func variant(locale string) int {
	if commaLocale(locale) {
		return 1
	}
	return 0
}

func (t *TypeDef) text(locale, name string) *template.Template {
	for _, l := range localeChain(locale) {
		if lt := t.locales[l]; lt != nil {
			if x, ok := lt.text[name]; ok {
				return x[variant(locale)]
			}
		}
	}
	return nil
}

func (t *TypeDef) html(locale, name string) *htmltemplate.Template {
	for _, l := range localeChain(locale) {
		if lt := t.locales[l]; lt != nil {
			if h, ok := lt.html[name]; ok {
				return h[variant(locale)]
			}
		}
	}
	return nil
}

// decode turns stored JSON data into a value of the sample's type (or a
// map without a sample).
func (t *TypeDef) decode(raw json.RawMessage) (any, error) {
	if t.Sample == nil {
		var m any
		if len(raw) == 0 {
			return map[string]any{}, nil
		}
		err := json.Unmarshal(raw, &m)
		return m, err
	}
	typ := reflect.TypeOf(t.Sample)
	ptr := typ.Kind() == reflect.Pointer
	if ptr {
		typ = typ.Elem()
	}
	v := reflect.New(typ)
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, v.Interface()); err != nil {
			return nil, err
		}
	}
	if ptr {
		return v.Interface(), nil
	}
	return v.Elem().Interface(), nil
}

// rendered is a message's text for one channel.
type rendered struct {
	Subject, Text, HTML, Title, Body, URL string
}

func execText(x *template.Template, v View) (string, error) {
	if x == nil {
		return "", nil
	}
	var b bytes.Buffer
	err := x.Execute(&b, v)
	return b.String(), err
}

// render runs the channel's templates in the locale (with fallback).
func (t *TypeDef) render(ch ChannelName, locale string, v View) (rendered, error) {
	var r rendered
	var err error
	if r.URL, err = execText(t.text(locale, "url.txt"), v); err != nil {
		return r, err
	}
	r.URL = strings.TrimSpace(r.URL)
	switch ch {
	case Mail:
		if r.Subject, err = execText(t.text(locale, "mail.subject.txt"), v); err != nil {
			return r, err
		}
		r.Subject = strings.Join(strings.Fields(r.Subject), " ") // one line
		if r.Text, err = execText(t.text(locale, "mail.txt"), v); err != nil {
			return r, err
		}
		if h := t.html(locale, "mail.html"); h != nil {
			var b bytes.Buffer
			if err := h.Execute(&b, v); err != nil {
				return r, err
			}
			r.HTML = b.String()
		}
		r.Title, r.Body = r.Subject, r.Text
		return r, nil
	case Log, Webhook:
		return r, nil
	}
	name := string(ch) + ".txt"
	if _, known := templateParts[ch]; !known && t.text(locale, name) == nil {
		// A custom channel without its own file uses the in-app text.
		name = "inapp.txt"
	}
	s, err := execText(t.text(locale, name), v)
	if err != nil {
		return r, err
	}
	s = strings.TrimSpace(s)
	switch ch {
	case InApp, Push:
		title, body, _ := strings.Cut(s, "\n")
		r.Title, r.Body = strings.TrimSpace(title), strings.TrimSpace(body)
	default:
		r.Body = s
	}
	r.Text = s
	return r, nil
}
