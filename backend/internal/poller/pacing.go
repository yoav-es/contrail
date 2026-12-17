package poller

import (
	"errors"
	"math"
	"time"

	"github.com/yoav-es/contrail/backend/internal/live"
)

// Pacing configures NextDelay (spec §3, "Pacing").
type Pacing struct {
	Interval       time.Duration // LIVE_POLL_INTERVAL
	MaxBackoff     time.Duration // LIVE_MAX_BACKOFF
	CreditsPerPoll int           // LIVE_CREDITS_PER_POLL, or the source's cost (New resolves 0)
}

// Pacing limits.
const (
	MinDelay         = time.Second      // never a tight loop, whatever the config
	MinRateLimitWait = 60 * time.Second // rate limited without a Retry-After
	JitterFraction   = 0.2              // ±20% on backoff delays
)

// Outcome is what pacing needs to know about the poll that just ended.
type Outcome struct {
	Err      error // nil on success
	Credits  *int  // credits left, when the source reports them
	Failures int   // consecutive failures including this one (0 on success)
}

// NextDelay chooses how long to wait before the next poll. It is a pure
// function: now and jitter are inputs, so tests pin both. jitter is a
// uniform random number in [-1, 1]; production passes rand.Float64()*2-1.
//
// Jitter spreads retries out: if many clients fail at the same moment and
// all back off by exactly the same amount, they all come back at the same
// moment too. ±20% breaks up that "thundering herd". It is applied to
// backoff only; on success the delay is exact.
func NextDelay(p Pacing, now time.Time, o Outcome, jitter float64) time.Duration {
	jitter = math.Max(-1, math.Min(1, jitter))
	var d time.Duration
	var rl *live.RateLimitError
	switch {
	case o.Err == nil:
		d = successDelay(p, now, o.Credits)
	case errors.As(o.Err, &rl) && rl.RetryAfter > 0:
		// Wait at least what the source asked for: the jitter only adds.
		d = scale(rl.RetryAfter, 1+JitterFraction*math.Abs(jitter))
	case errors.Is(o.Err, live.ErrRateLimited):
		d = max(scale(backoff(p, o.Failures), 1+JitterFraction*jitter), MinRateLimitWait)
	default:
		d = scale(backoff(p, o.Failures), 1+JitterFraction*jitter)
	}
	return max(d, MinDelay)
}

// successDelay: the interval, or with a credit budget, what's left of the
// day spread over the polls the credits still pay for. The budget resets
// at 00:00 UTC.
func successDelay(p Pacing, now time.Time, credits *int) time.Duration {
	if credits == nil {
		return p.Interval
	}
	now = now.UTC()
	reset := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, time.UTC)
	left := reset.Sub(now)
	polls := *credits / max(1, p.CreditsPerPoll)
	if polls <= 0 {
		return max(p.Interval, left) // out of credits: wait for the reset
	}
	return max(p.Interval, left/time.Duration(polls))
}

// backoff is interval × 2^(n-1), capped at MaxBackoff.
func backoff(p Pacing, failures int) time.Duration {
	n := max(1, failures)
	d := p.Interval
	for i := 1; i < n && d < p.MaxBackoff; i++ {
		d *= 2 // doubling step by step can't overflow before the cap
	}
	return min(d, p.MaxBackoff)
}

func scale(d time.Duration, f float64) time.Duration {
	return time.Duration(float64(d) * f)
}

// pacer keeps the consecutive-failure count between polls and calls
// NextDelay. jitter returns a uniform number in [-1, 1].
type pacer struct {
	p        Pacing
	jitter   func() float64
	failures int
}

func newPacer(p Pacing, jitter func() float64) *pacer { return &pacer{p: p, jitter: jitter} }

func (pc *pacer) next(now time.Time, err error, credits *int) time.Duration {
	if err == nil {
		pc.failures = 0 // a success resets the failure count
	} else {
		pc.failures++
	}
	return NextDelay(pc.p, now, Outcome{Err: err, Credits: credits, Failures: pc.failures}, pc.jitter())
}
