package billing

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/domain"
)

// PlanDef is a declared plan. Build it with Plan.
type PlanDef struct {
	Name string
	// Title is the name shown to people (default: Name, capitalized).
	Title string
	// Recurring prices by interval and currency, in minor units per period.
	Recurring map[Interval]map[Currency]int64
	// TrialDays of a first subscription (0 = none).
	TrialDays int
	Features  []string
	Limits    Limits
	Meters    []MeterDef
	// Default marks the plan of customers without a subscription.
	Default bool
	// Rank orders plans for upgrades (declaration order by default).
	Rank int
}

// MeterDef is a metered price of a plan.
type MeterDef struct {
	Meter string
	Unit  string
	// UnitMicros per currency: millionths of the major unit per unit.
	UnitMicros map[Currency]int64
	// IncludedUnits are free each period (whole units).
	IncludedUnits int64
}

// Limits caps resources of a plan ("projects": 3); -1 = unlimited.
type Limits map[string]int64

// PlanOption configures a plan: the functions below, or Limits.
type PlanOption interface{ applyPlan(*PlanDef) error }

type planFunc func(*PlanDef) error

func (f planFunc) applyPlan(p *PlanDef) error { return f(p) }

// applyPlan makes Limits a PlanOption: Plan("free", Limits{"projects": 3}).
func (l Limits) applyPlan(p *PlanDef) error {
	for k, v := range l {
		p.Limits[k] = v
	}
	return nil
}

// Plan declares a plan: a lower-case name and its prices, features,
// limits and meters. A plan without prices is free.
func Plan(name string, opts ...PlanOption) PlanDef {
	p := PlanDef{Name: name, Recurring: map[Interval]map[Currency]int64{}, Limits: Limits{}}
	for _, o := range opts {
		if err := o.applyPlan(&p); err != nil {
			p.Name = "\x00" + err.Error() // reported by Define
			return p
		}
	}
	return p
}

func price(iv Interval, cur string, amount int64) PlanOption {
	return planFunc(func(p *PlanDef) error {
		c, err := domain.ParseCurrency(cur)
		if err != nil {
			return err
		}
		if amount < 0 {
			return errors.New("negative price")
		}
		if p.Recurring[iv] == nil {
			p.Recurring[iv] = map[Currency]int64{}
		}
		p.Recurring[iv][c] = amount
		return nil
	})
}

// Monthly prices the plan per month, in minor units (Monthly("BRL", 49_00)).
func Monthly(currency string, amount int64) PlanOption { return price(Month, currency, amount) }

// Yearly prices the plan per year, in minor units.
func Yearly(currency string, amount int64) PlanOption { return price(Year, currency, amount) }

// Trial gives a customer's first subscription days free.
func Trial(days int) PlanOption {
	return planFunc(func(p *PlanDef) error {
		if days < 0 || days > 365 {
			return errors.New("trial is 0 to 365 days")
		}
		p.TrialDays = days
		return nil
	})
}

// Features the plan includes (Require checks them).
func Features(names ...string) PlanOption {
	return planFunc(func(p *PlanDef) error { p.Features = append(p.Features, names...); return nil })
}

// WithLimits sets the plan's limits (Within checks them).
func WithLimits(l Limits) PlanOption {
	return planFunc(func(p *PlanDef) error {
		for k, v := range l {
			p.Limits[k] = v
		}
		return nil
	})
}

// Title is the plan's name for people.
func Title(t string) PlanOption { return planFunc(func(p *PlanDef) error { p.Title = t; return nil }) }

// Default makes this the plan of customers without a subscription (a
// free plan; one per catalog).
func Default() PlanOption { return planFunc(func(p *PlanDef) error { p.Default = true; return nil }) }

// MeterOption configures a metered price.
type MeterOption func(*MeterDef) error

// Metered charges usage of meter (recorded with RecordUsage) per unit.
func Metered(meter, unit string, opts ...MeterOption) PlanOption {
	return planFunc(func(p *PlanDef) error {
		m := MeterDef{Meter: meter, Unit: unit, UnitMicros: map[Currency]int64{}}
		for _, o := range opts {
			if err := o(&m); err != nil {
				return err
			}
		}
		p.Meters = append(p.Meters, m)
		return nil
	})
}

// PerUnit is the price of one unit in micros (millionths of the major
// unit): PerUnit("BRL", 1_000) is R$ 0,001.
func PerUnit(currency string, micros int64) MeterOption {
	return func(m *MeterDef) error {
		c, err := domain.ParseCurrency(currency)
		if err != nil {
			return err
		}
		if micros < 0 {
			return errors.New("negative unit price")
		}
		m.UnitMicros[c] = micros
		return nil
	}
}

// Included units are free each period.
func Included(units int64) MeterOption {
	return func(m *MeterDef) error {
		if units < 0 || units > 1<<40 {
			return errors.New("included units out of range")
		}
		m.IncludedUnits = units
		return nil
	}
}

// Free reports whether the plan has no price.
func (p *PlanDef) Free() bool { return len(p.Recurring) == 0 && len(p.Meters) == 0 }

// Has reports whether the plan includes feature.
func (p *PlanDef) Has(feature string) bool {
	for _, f := range p.Features {
		if f == feature {
			return true
		}
	}
	return false
}

// Limit is the plan's limit of resource: ok false when the plan has none
// (not allowed), n = -1 when unlimited.
func (p *PlanDef) Limit(resource string) (n int64, ok bool) {
	n, ok = p.Limits[resource]
	return n, ok
}

// Plans is the catalog. Define builds it; New refuses one with errors.
type Plans struct {
	list []*PlanDef
	m    map[string]*PlanDef
	errs []error
	def  *PlanDef
}

var (
	planRE    = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,39}$`)
	featureRE = regexp.MustCompile(`^[a-z][a-z0-9_.:-]{0,63}$`)
)

// Define builds the catalog.
func Define(plans ...PlanDef) Plans {
	c := Plans{m: map[string]*PlanDef{}}
	for i := range plans {
		p := plans[i]
		if p.Rank == 0 {
			p.Rank = i + 1
		}
		if err := c.check(&p); err != nil {
			c.errs = append(c.errs, err)
			continue
		}
		if p.Title == "" {
			p.Title = strings.ToUpper(p.Name[:1]) + p.Name[1:]
		}
		c.m[p.Name] = &p
		c.list = append(c.list, &p)
		if p.Default {
			c.def = &p
		}
	}
	return c
}

func (c *Plans) check(p *PlanDef) error {
	if strings.HasPrefix(p.Name, "\x00") {
		return fmt.Errorf("billing: plan: %s", p.Name[1:])
	}
	switch {
	case !planRE.MatchString(p.Name):
		return fmt.Errorf("billing: invalid plan name %q (lower case, digits, _ or -)", p.Name)
	case c.m[p.Name] != nil:
		return fmt.Errorf("billing: plan %q declared twice", p.Name)
	case p.Default && c.def != nil:
		return fmt.Errorf("billing: plans %q and %q are both Default", c.def.Name, p.Name)
	case p.Default && !p.Free():
		return fmt.Errorf("billing: the default plan %q must be free", p.Name)
	case p.TrialDays > 0 && p.Free():
		return fmt.Errorf("billing: free plan %q has a trial", p.Name)
	}
	for _, f := range p.Features {
		if !featureRE.MatchString(f) {
			return fmt.Errorf("billing: plan %s: invalid feature %q", p.Name, f)
		}
	}
	for k, v := range p.Limits {
		if !featureRE.MatchString(k) || v < -1 {
			return fmt.Errorf("billing: plan %s: invalid limit %q: %d (-1 = unlimited)", p.Name, k, v)
		}
	}
	seen := map[string]bool{}
	for _, m := range p.Meters {
		switch {
		case !domain.ValidMeter(m.Meter):
			return fmt.Errorf("billing: plan %s: invalid meter %q", p.Name, m.Meter)
		case seen[m.Meter]:
			return fmt.Errorf("billing: plan %s: meter %s twice", p.Name, m.Meter)
		case len(m.UnitMicros) == 0:
			return fmt.Errorf("billing: plan %s: meter %s has no PerUnit price", p.Name, m.Meter)
		}
		seen[m.Meter] = true
		for cur := range m.UnitMicros {
			if len(p.Recurring) > 0 && !p.hasCurrency(cur) {
				return fmt.Errorf("billing: plan %s: meter %s is priced in %s, the plan is not", p.Name, m.Meter, cur)
			}
		}
	}
	return nil
}

func (p *PlanDef) hasCurrency(cur Currency) bool {
	for _, byCur := range p.Recurring {
		if _, ok := byCur[cur]; ok {
			return true
		}
	}
	return false
}

// Err reports the declaration errors (also returned by New).
func (c Plans) Err() error { return errors.Join(c.errs...) }

// Get returns a declared plan.
func (c Plans) Get(name string) (*PlanDef, bool) {
	p, ok := c.m[name]
	return p, ok
}

// Default is the plan of customers without a subscription (nil if none).
func (c Plans) Default() *PlanDef { return c.def }

// All lists the plans by rank.
func (c Plans) All() []*PlanDef {
	out := append([]*PlanDef(nil), c.list...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Rank < out[j].Rank })
	return out
}

// cheapestWith is the lowest-ranked plan for which ok holds ("" if none).
func (c Plans) cheapestWith(ok func(*PlanDef) bool) string {
	for _, p := range c.All() {
		if ok(p) {
			return p.Name
		}
	}
	return ""
}

// price keys of a plan.
func recurringKey(plan string, iv Interval) string { return "plan:" + plan + ":" + string(iv) }
func meterKey(plan, meter string) string           { return "meter:" + plan + ":" + meter }
