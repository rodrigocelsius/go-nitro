package billing

import (
	"context"
	"errors"
	"fmt"
	"time"

	nitrodomain "github.com/rodrigocelsius/go-nitro/core/v3/domain"
)

// RoundResult counts what a round did.
type RoundResult struct {
	Invoiced, Charged, Paid, Failed, Suspended, TrialNotices int
	// Skipped is true when another replica holds the round's lease.
	Skipped bool
}

const roundLock = "round"

// RunRound does the periodic work once: trial-end notices, closing the
// periods that ended (issuing their invoices), and collecting the open
// invoices whose attempt is due. One replica runs it at a time (lease);
// running it again is safe: periods close once and invoices are claimed
// before each charge.
func (b *Billing) RunRound(ctx context.Context) (res RoundResult, err error) {
	ctx, sp := span(ctx, "round")
	start := time.Now()
	defer func() {
		sp.SetAttribute("billing.invoiced", res.Invoiced)
		sp.SetAttribute("billing.charged", res.Charged)
		if err != nil {
			sp.SetAttribute("error", err.Error())
		}
		sp.End()
		if !res.Skipped {
			nitrodomain.DefaultMeter().Histogram("billing.round.duration_ms").Record(float64(time.Since(start).Milliseconds()))
		}
	}()
	return b.runRound(ctx)
}

func (b *Billing) runRound(ctx context.Context) (RoundResult, error) {
	var res RoundResult
	if err := b.sync(ctx); err != nil {
		return res, err
	}
	now := b.clock()
	ok, err := b.store.Lock(ctx, roundLock, b.owner, now, now.Add(15*time.Minute))
	if err != nil {
		return res, err
	}
	if !ok {
		res.Skipped = true
		return res, nil
	}
	defer func() { _ = b.store.Unlock(context.WithoutCancel(ctx), roundLock, b.owner) }()

	trials, err := b.store.TrialsEnding(ctx, now.Add(b.cfg.TrialNotice), 500)
	if err != nil {
		return res, err
	}
	for _, s := range trials {
		if err := b.trialNotice(ctx, s.ID); err != nil {
			return res, fmt.Errorf("subscription %s: %w", s.ID, err)
		}
		res.TrialNotices++
	}
	for {
		due, err := b.store.DueSubscriptions(ctx, b.clock(), 200)
		if err != nil {
			return res, err
		}
		n := 0
		for _, s := range due {
			closed, err := b.closePeriod(ctx, s.ID)
			if err != nil {
				return res, fmt.Errorf("subscription %s: %w", s.ID, err)
			}
			if closed {
				res.Invoiced++
				n++
			}
		}
		if len(due) < 200 || n == 0 {
			break
		}
	}
	open, err := b.store.InvoicesToCharge(ctx, b.clock(), 500)
	if err != nil {
		return res, err
	}
	for _, inv := range open {
		out, err := b.collect(ctx, inv.ID)
		if err != nil {
			return res, fmt.Errorf("invoice %s: %w", inv.Number, err)
		}
		switch out {
		case outcomeSkipped:
			continue
		case outcomePaid:
			res.Paid++
		case outcomeFailed:
			res.Failed++
		case outcomeSuspended:
			res.Failed++
			res.Suspended++
		}
		res.Charged++
	}
	return res, nil
}

func (b *Billing) trialNotice(ctx context.Context, id string) error {
	return b.inTx(ctx, func(ctx context.Context) error {
		s, err := b.store.Subscription(ctx, id)
		if err != nil || s.TrialNoticeSent || s.Status != SubTrialing {
			return err
		}
		c, err := b.store.Customer(ctx, s.CustomerID)
		if err != nil {
			return err
		}
		s.TrialNoticeSent = true
		if err := b.store.UpdateSubscription(ctx, s); err != nil {
			return err
		}
		return b.emit(ctx, EventTrialWillEnd, c, map[string]any{"subscription": s, "trial_end": s.TrialEnd})
	})
}

// DeliverEvents hands due outbox events to Hooks.OnEvent; a failed event
// is retried with backoff (30s doubling, up to 1h). Returns how many were
// delivered.
func (b *Billing) DeliverEvents(ctx context.Context) (int, error) {
	delivered := 0
	for {
		now := b.clock()
		list, err := b.store.ClaimEvents(ctx, now, now.Add(time.Minute), 100)
		if err != nil || len(list) == 0 {
			return delivered, err
		}
		for _, e := range list {
			var herr error
			if b.hooks.OnEvent != nil {
				herr = b.callHook(ctx, *e)
			}
			if herr != nil {
				wait := 30 * time.Second << min(e.Attempts, 7)
				next := b.clock().Add(min(wait, time.Hour))
				if err := b.store.FinishEvent(ctx, e.ID, time.Time{}, &next, clip(herr.Error(), 300)); err != nil {
					return delivered, err
				}
				continue
			}
			if err := b.store.FinishEvent(ctx, e.ID, b.clock(), nil, ""); err != nil {
				return delivered, err
			}
			delivered++
		}
		if len(list) < 100 {
			return delivered, nil
		}
	}
}

func (b *Billing) callHook(ctx context.Context, e Event) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("billing: OnEvent panicked: %v", p)
		}
	}()
	return b.hooks.OnEvent(ctx, e)
}

// ErrRunning is returned by Start when it already runs.
var ErrRunning = errors.New("billing: already running")

// Start runs the round every Config.RoundInterval and delivers events as
// soon as they are committed, until ctx ends.
func (b *Billing) Start(ctx context.Context) error {
	if err := b.sync(ctx); err != nil {
		return err
	}
	round := time.NewTicker(b.cfg.RoundInterval)
	defer round.Stop()
	poll := time.NewTicker(5 * time.Second)
	defer poll.Stop()
	run := func() {
		if _, err := b.RunRound(ctx); err != nil && ctx.Err() == nil {
			b.log.Error("billing: round", "err", err)
		}
	}
	deliver := func() {
		if _, err := b.DeliverEvents(ctx); err != nil && ctx.Err() == nil {
			b.log.Error("billing: events", "err", err)
		}
	}
	run()
	deliver()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-round.C:
			run()
			deliver()
		case <-b.wake:
			deliver()
		case <-poll.C:
			deliver()
		}
	}
}
