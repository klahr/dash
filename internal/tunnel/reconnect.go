package tunnel

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"time"
)

// stableUptime is how long a connection must have lasted for its drop to
// count as a fresh outage, which starts the backoff from minB again.
const stableUptime = 30 * time.Second

// slowBackoff is how reconnect waits after a drop that says reconnecting
// at once would do harm: the hub replaced this runner's connection with
// another runner's using the same token (ErrReplaced). It waits min, doubling
// while that keeps happening, up to max; a connection that lasted steady
// starts it over.
type slowBackoff struct {
	is       func(error) bool
	min, max time.Duration
	steady   time.Duration
}

// reconnect calls dial, which serves one connection until it drops, again and
// again until ctx ends or fatal(err) says the error is final. Between calls
// it waits with exponential backoff from minB up to maxB, with jitter, so
// runners don't all knock at once after a hub restart (and as slow says
// after one of its errors, if slow isn't nil). what names the connection in
// the log. It returns ctx.Err() or the fatal error.
func reconnect(ctx context.Context, what string, minB, maxB time.Duration, dial func(context.Context) error, fatal func(error) bool, slow *slowBackoff) error {
	return reconnectClock(ctx, what, minB, maxB, dial, fatal, slow, time.Now, time.After)
}

// reconnectClock is reconnect with its clock passed in: now reads the time
// and after waits, as time.Now and time.After do. Tests use it to record the
// waits and fake how long a connection stayed up.
func reconnectClock(ctx context.Context, what string, minB, maxB time.Duration, dial func(context.Context) error, fatal func(error) bool,
	slow *slowBackoff, now func() time.Time, after func(time.Duration) <-chan time.Time) error {
	backoff := minB
	var slowNext time.Duration // the next slow wait (0: slow.min)
	for {
		start := now()
		err := dial(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if fatal != nil && fatal(err) {
			return err
		}
		up := now().Sub(start)
		if up > stableUptime {
			backoff = minB // it was up for a while: this is a fresh outage
		}
		if slow != nil && up > slow.steady {
			slowNext = 0
		}
		var wait time.Duration
		if slow != nil && slow.is(err) {
			if slowNext == 0 {
				slowNext = slow.min
			}
			wait = slowNext/2 + rand.N(slowNext/2+1)
			slowNext = min(slowNext*2, slow.max)
			backoff = minB // once it waited this long, the next drop is a fresh one
			slog.Error("runner: "+what+" connection closed by the hub: another runner is using this runner's token. "+
				"Stop the extra runner (find it with: pgrep -fl 'dash runner'); waiting before connecting again",
				"err", err, "in", wait.Round(time.Second))
		} else {
			wait = backoff/2 + rand.N(backoff/2+1)
			backoff = min(backoff*2, maxB)
			slog.Warn("runner: "+what+" connection lost, retrying", "err", err, "in", wait.Round(time.Millisecond))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-after(wait):
		}
	}
}

// isReplaced is slowBackoff.is for the hub's tunnel.
func isReplaced(err error) bool { return errors.Is(err, ErrReplaced) }
