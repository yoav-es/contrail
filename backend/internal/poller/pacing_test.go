package poller

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/yoav-es/contrail/backend/internal/live"
)

func intp(n int) *int { return &n }

func TestNextDelay(t *testing.T) {
	p := Pacing{Interval: 30 * time.Second, MaxBackoff: 10 * time.Minute, CreditsPerPoll: 4}
	noon := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC) // 12 h to the credit reset
	boom := errors.New("boom")
	rl := fmt.Errorf("source: %w", live.ErrRateLimited)
	retry := fmt.Errorf("source: %w", &live.RateLimitError{RetryAfter: 5 * time.Minute})

	tests := []struct {
		name   string
		p      Pacing
		now    time.Time
		o      Outcome
		jitter float64
		want   time.Duration
	}{
		{"success", p, noon, Outcome{}, 0, 30 * time.Second},
		{"success ignores jitter", p, noon, Outcome{}, 1, 30 * time.Second},
		// 4000 credits / 4 = 1000 polls over 12 h: 43.2 s each.
		{"credits spread over the day", p, noon, Outcome{Credits: intp(4000)}, 0, 43200 * time.Second / 1000},
		{"plenty of credits: the interval", p, noon, Outcome{Credits: intp(400000)}, 0, 30 * time.Second},
		{"out of credits: wait for the reset", p, noon, Outcome{Credits: intp(3)}, 0, 12 * time.Hour},
		{"credits, other timezone", p, noon.In(time.FixedZone("x", 5*3600)), Outcome{Credits: intp(4000)}, 0, 43200 * time.Second / 1000},
		{"error 1", p, noon, Outcome{Err: boom, Failures: 1}, 0, 30 * time.Second},
		{"error 2", p, noon, Outcome{Err: boom, Failures: 2}, 0, 60 * time.Second},
		{"error 4", p, noon, Outcome{Err: boom, Failures: 4}, 0, 240 * time.Second},
		{"error capped", p, noon, Outcome{Err: boom, Failures: 7}, 0, 10 * time.Minute},
		{"error huge n, no overflow", p, noon, Outcome{Err: boom, Failures: 1000}, 0, 10 * time.Minute},
		{"error jitter +20%", p, noon, Outcome{Err: boom, Failures: 2}, 1, 72 * time.Second},
		{"error jitter -20%", p, noon, Outcome{Err: boom, Failures: 2}, -1, 48 * time.Second},
		{"cap then jitter", p, noon, Outcome{Err: boom, Failures: 20}, 1, 12 * time.Minute},
		{"jitter clamped", p, noon, Outcome{Err: boom, Failures: 2}, 5, 72 * time.Second},
		{"rate limited, no Retry-After: floor 60 s", p, noon, Outcome{Err: rl, Failures: 1}, -1, 60 * time.Second},
		{"rate limited, no Retry-After: backoff above the floor", p, noon, Outcome{Err: rl, Failures: 4}, 0, 240 * time.Second},
		{"rate limited with Retry-After", p, noon, Outcome{Err: retry, Failures: 1}, 0, 5 * time.Minute},
		{"Retry-After jitter only adds", p, noon, Outcome{Err: retry, Failures: 1}, -1, 6 * time.Minute},
		{"floor 1 s on success", Pacing{Interval: time.Millisecond, MaxBackoff: time.Second}, noon, Outcome{}, 0, time.Second},
		{"floor 1 s on error", Pacing{Interval: time.Millisecond, MaxBackoff: time.Millisecond}, noon, Outcome{Err: boom, Failures: 3}, -1, time.Second},
		{"floor 1 s with zero config", Pacing{}, noon, Outcome{Err: boom, Failures: 1}, 0, time.Second},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := NextDelay(tc.p, tc.now, tc.o, tc.jitter); got != tc.want {
				t.Fatalf("NextDelay = %s, want %s", got, tc.want)
			}
		})
	}
}

// Over the whole jitter range the delay stays within ±20% of the base.
func TestNextDelayJitterBounds(t *testing.T) {
	p := Pacing{Interval: 30 * time.Second, MaxBackoff: 10 * time.Minute}
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	for n := 1; n <= 10; n++ {
		base := NextDelay(p, now, Outcome{Err: errors.New("x"), Failures: n}, 0)
		for j := -1.0; j <= 1.0; j += 0.05 {
			d := NextDelay(p, now, Outcome{Err: errors.New("x"), Failures: n}, j)
			if float64(d) < 0.8*float64(base)-1 || float64(d) > 1.2*float64(base)+1 {
				t.Fatalf("n=%d jitter=%.2f: %s outside ±20%% of %s", n, j, d, base)
			}
		}
	}
}

// Pacer is the stateful wrapper: failures count up and a success resets them.
func TestPacer(t *testing.T) {
	p := Pacing{Interval: 30 * time.Second, MaxBackoff: 10 * time.Minute}
	pc := newPacer(p, func() float64 { return 0 })
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	boom := errors.New("boom")
	steps := []struct {
		err  error
		want time.Duration
	}{
		{boom, 30 * time.Second}, {boom, time.Minute}, {boom, 2 * time.Minute},
		{nil, 30 * time.Second}, // success resets the count
		{boom, 30 * time.Second},
	}
	for i, s := range steps {
		if got := pc.next(now, s.err, nil); got != s.want {
			t.Fatalf("step %d: %s, want %s", i, got, s.want)
		}
	}
}
