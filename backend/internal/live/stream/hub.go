// Package stream is the live stream hub (docs/specs/live-ui.md §1): it
// listens for the poller's NOTIFY, reads the current picture from the
// database once per poll, keeps it in memory and pushes it to every open
// /live/stream client.
//
// Three kinds of goroutine work together, and each piece of state has
// exactly one owner:
//
//   - the hub goroutine (run) owns the subscriber set and the refresh
//     state. Nobody else touches them, so they need no mutex: other
//     goroutines ask the hub to act by sending it a message on a channel.
//     ("Don't communicate by sharing memory; share memory by
//     communicating.")
//   - the listen goroutine owns the dedicated LISTEN connection and turns
//     each notification into a message for the hub.
//   - a refresh goroutine, at most one at a time, reads the database and
//     sends the result back, so the hub keeps answering subscribers while
//     a read is running.
//
// The current picture is the one value read from many goroutines at once
// (every handler, /live/snapshot): it sits in an atomic.Pointer.
package stream

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yoav-es/contrail/backend/internal/clock"
	"github.com/yoav-es/contrail/backend/internal/metrics"
)

// Reader reads the whole current picture. The hub calls it once per
// refresh; tests pass a fake.
type Reader interface {
	Read(ctx context.Context) (*Picture, error)
}

// Listener opens LISTEN connections; tests pass a fake.
type Listener interface {
	Listen(ctx context.Context) (Conn, error)
}

// Conn is one open LISTEN connection.
type Conn interface {
	// Wait blocks until a notification arrives and returns its payload, or
	// fails when the connection breaks or ctx ends.
	Wait(ctx context.Context) (string, error)
	Close(ctx context.Context) error
}

// Errors from Subscribe.
var (
	ErrFull   = errors.New("too many stream clients")
	ErrClosed = errors.New("live stream hub is not running")
)

// Defaults from the spec (§1, §2, §6).
const (
	DefaultMaxClients = 200
	DefaultRefresh    = 60 * time.Second
	// subscriberBuffer is how many pictures a slow client may fall behind
	// before it is dropped.
	subscriberBuffer = 4
	minBackoff       = time.Second
	maxBackoff       = 30 * time.Second
	// startupTimeout bounds the first LISTEN connect, so a database that
	// doesn't answer can't hold up the API's startup.
	startupTimeout = 10 * time.Second
)

// Refresh triggers, the label of contrail_live_stream_refresh_total.
const (
	TriggerNotify    = "notify"
	TriggerTimer     = "timer"
	TriggerReconnect = "reconnect"
	TriggerStartup   = "startup"
)

// Config tunes a Hub. Zero values mean the defaults.
type Config struct {
	MaxClients int           // LIVE_STREAM_MAX_CLIENTS
	Refresh    time.Duration // LIVE_STREAM_REFRESH
	Clock      clock.Clock
	Metrics    *metrics.Metrics // nil records nothing
	Log        *slog.Logger
}

// Hub fans the live picture out to the stream clients.
type Hub struct {
	cfg      Config
	reader   Reader
	listener Listener

	// picture is written by the hub goroutine and read by any goroutine.
	// atomic.Pointer makes the swap a single indivisible step: a reader
	// sees the old picture or the new one, never half of each, and needs
	// no lock. It works because a Picture is never changed once stored.
	picture atomic.Pointer[Picture]

	// Channels into the hub goroutine. Sending on one is the only way
	// other goroutines change the hub's state.
	subscribe   chan subRequest
	unsubscribe chan *Subscription
	// notify and reconnect have a buffer of 1 and are sent to without
	// blocking (see signal): many signals before the hub looks collapse
	// into one, which is exactly the coalescing the spec asks for.
	notify    chan struct{}
	reconnect chan struct{}

	started   atomic.Bool
	cancel    context.CancelFunc
	done      chan struct{} // closed when the hub goroutine has returned
	listening chan struct{} // closed when the listen goroutine has returned
	closeOnce sync.Once
}

// New returns a hub; call Start to run it.
func New(cfg Config, r Reader, l Listener) *Hub {
	if cfg.MaxClients <= 0 {
		cfg.MaxClients = DefaultMaxClients
	}
	if cfg.Refresh <= 0 {
		cfg.Refresh = DefaultRefresh
	}
	if cfg.Clock == nil {
		cfg.Clock = clock.Real{}
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	return &Hub{
		cfg: cfg, reader: r, listener: l,
		subscribe:   make(chan subRequest),
		unsubscribe: make(chan *Subscription),
		notify:      make(chan struct{}, 1),
		reconnect:   make(chan struct{}, 1),
		done:        make(chan struct{}),
		listening:   make(chan struct{}),
	}
}

// Start opens the LISTEN connection, builds the first picture, then runs
// the hub in the background until ctx ends or Close is called. Listening
// starts before the first read, so a poll that commits in between is
// heard rather than lost. Neither failure is fatal: an empty picture is
// served and the listen loop keeps retrying.
func (h *Hub) Start(ctx context.Context) {
	// WithCancel derives a context that ends when ctx does or when cancel
	// is called, whichever is first; Close uses cancel. Every goroutine
	// below watches ctx.Done(), so one call stops them all.
	ctx, h.cancel = context.WithCancel(ctx)

	cctx, cancel := context.WithTimeout(ctx, startupTimeout)
	conn, err := h.listener.Listen(cctx)
	cancel()
	if err != nil {
		h.cfg.Log.WarnContext(ctx, "live stream: LISTEN failed; retrying", "err", err)
		conn = nil
	}

	h.cfg.Metrics.StreamRefresh(TriggerStartup)
	p, err := h.reader.Read(ctx)
	if err != nil {
		h.cfg.Log.ErrorContext(ctx, "live stream: first picture failed; serving an empty one", "err", err)
		p = emptyPicture(h.cfg.Clock.Now())
	}
	h.picture.Store(p)

	h.started.Store(true)
	go h.run(ctx)
	go h.listen(ctx, conn)
}

// Close stops the hub: every subscriber's channel is closed, so the stream
// handlers return. It waits for the hub's goroutines and is safe to call
// more than once, or without Start. It fits http.Server.RegisterOnShutdown.
func (h *Hub) Close() {
	// sync.Once runs the function the first time only, however many
	// goroutines call Close.
	h.closeOnce.Do(func() {
		if !h.started.Load() {
			return
		}
		h.cancel()
		<-h.done
		<-h.listening
	})
}

// Picture is the current picture, nil before Start.
func (h *Hub) Picture() *Picture { return h.picture.Load() }

// Subscription is one stream client's feed of new pictures.
type Subscription struct {
	hub  *Hub
	c    chan *Picture
	gone chan struct{} // closed with c, but never holds buffered pictures
	once sync.Once
}

// C delivers every new picture. The hub closes it when it drops the
// client for falling behind, and when it shuts down.
func (s *Subscription) C() <-chan *Picture { return s.c }

// Gone is closed when the hub lets go of the client: dropped for falling
// behind, unsubscribed, or shut down. Unlike C, it doesn't first deliver
// the pictures still buffered, so a handler can stop at once, even in the
// middle of a write to a client that has stopped reading.
func (s *Subscription) Gone() <-chan struct{} { return s.gone }

// Close unsubscribes. Safe to call more than once and after the hub ends.
func (s *Subscription) Close() {
	s.once.Do(func() {
		select {
		case s.hub.unsubscribe <- s:
		case <-s.hub.done: // the hub has gone; it closed everything already
		}
	})
}

type subRequest struct {
	reply chan subReply // buffered, so the hub never waits on the reply
}

type subReply struct {
	sub *Subscription
	pic *Picture
	err error
}

// Subscribe registers a client. It returns the subscription and the
// picture current at that moment: every later picture arrives on C, so
// the client misses none and gets none twice. ErrFull means the client
// limit is reached, ErrClosed that the hub isn't running.
func (h *Hub) Subscribe(ctx context.Context) (*Subscription, *Picture, error) {
	if !h.started.Load() {
		return nil, nil, ErrClosed
	}
	req := subRequest{reply: make(chan subReply, 1)}
	// select waits on several channel operations at once and runs the
	// first one that can proceed. Here: hand the request to the hub,
	// unless the hub has stopped or the client has gone.
	select {
	case h.subscribe <- req:
	case <-h.done:
		return nil, nil, ErrClosed
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	r := <-req.reply // the hub replies at once to every request it takes
	return r.sub, r.pic, r.err
}

type refreshResult struct {
	pic *Picture
	err error
}

// run is the hub goroutine. All the state below is local to it: the
// subscriber set, whether a refresh is running and what should follow it.
func (h *Hub) run(ctx context.Context) {
	defer close(h.done)

	subs := map[*Subscription]struct{}{}
	results := make(chan refreshResult, 1) // buffered: a refresh never waits for run
	refreshing := false
	pending := "" // the trigger of the refresh to run after the current one

	start := func(trigger string) {
		refreshing = true
		h.cfg.Metrics.StreamRefresh(trigger)
		go func() {
			p, err := h.reader.Read(ctx)
			results <- refreshResult{p, err}
		}()
	}
	// request starts a refresh, or, while one runs, books exactly one more.
	// Refreshes never overlap, and a burst of notifications during a read
	// costs one extra read, not one per notification.
	request := func(trigger string) {
		if refreshing {
			if pending == "" {
				pending = trigger
			}
			return
		}
		start(trigger)
	}
	drop := func(s *Subscription) {
		delete(subs, s)
		close(s.c) // only this goroutine closes subscriber channels: never twice
		close(s.gone)
		h.cfg.Metrics.SetStreamClients(len(subs))
	}

	timer := h.cfg.Clock.NewTimer(h.cfg.Refresh)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			for s := range subs {
				drop(s)
			}
			return

		case req := <-h.subscribe:
			if len(subs) >= h.cfg.MaxClients {
				req.reply <- subReply{err: ErrFull}
				continue
			}
			s := &Subscription{hub: h, c: make(chan *Picture, subscriberBuffer), gone: make(chan struct{})}
			subs[s] = struct{}{}
			h.cfg.Metrics.SetStreamClients(len(subs))
			req.reply <- subReply{sub: s, pic: h.picture.Load()}

		case s := <-h.unsubscribe:
			if _, ok := subs[s]; ok { // already gone if it was dropped
				drop(s)
			}

		case <-h.notify:
			request(TriggerNotify)
		case <-h.reconnect:
			request(TriggerReconnect)
		case <-timer.C():
			request(TriggerTimer)

		case res := <-results:
			refreshing = false
			// The safety timer counts from the last refresh, whatever
			// caused it: it only fires after Refresh without any.
			timer.Reset(h.cfg.Refresh)
			if res.err != nil {
				if ctx.Err() == nil {
					h.cfg.Log.ErrorContext(ctx, "live stream: refresh failed; keeping the last picture", "err", res.err)
				}
			} else {
				h.picture.Store(res.pic)
				for s := range subs {
					// A send inside select with a default case never
					// blocks: if the buffer (4 pictures) is full, default
					// runs instead. One stuck client can't stall the rest.
					select {
					case s.c <- res.pic:
					default:
						drop(s)
						h.cfg.Metrics.StreamDropped()
					}
				}
			}
			if pending != "" {
				t := pending
				pending = ""
				start(t)
			}
		}
	}
}

// signal sends on a channel of buffer 1 without blocking: if a signal is
// already waiting, this one merges with it.
func signal(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// listen is the listen goroutine. It waits for notifications on conn and
// reconnects with backoff (1 s doubling to 30 s) whenever it breaks.
// After a reconnect it asks for a refresh: notifications sent while it was
// disconnected are lost.
func (h *Hub) listen(ctx context.Context, conn Conn) {
	defer close(h.listening)
	defer func() {
		if conn != nil {
			_ = conn.Close(context.WithoutCancel(ctx))
		}
	}()

	backoff := minBackoff
	for {
		if conn == nil {
			if !h.sleep(ctx, backoff) {
				return
			}
			c, err := h.listener.Listen(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				backoff = min(2*backoff, maxBackoff)
				h.cfg.Log.WarnContext(ctx, "live stream: LISTEN reconnect failed", "err", err, "retry_in", backoff.String())
				continue
			}
			conn, backoff = c, minBackoff
			h.cfg.Metrics.StreamReconnect()
			h.cfg.Log.InfoContext(ctx, "live stream: LISTEN reconnected")
			signal(h.reconnect)
		}

		payload, err := conn.Wait(ctx)
		if err != nil {
			_ = conn.Close(context.WithoutCancel(ctx))
			conn = nil
			if ctx.Err() != nil {
				return
			}
			h.cfg.Log.WarnContext(ctx, "live stream: LISTEN connection lost", "err", err)
			continue
		}
		h.cfg.Log.DebugContext(ctx, "live stream: notification", "poll_id", payload)
		signal(h.notify)
	}
}

// sleep waits d, or less if ctx ends; it reports whether to go on.
func (h *Hub) sleep(ctx context.Context, d time.Duration) bool {
	t := h.cfg.Clock.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C():
		return true
	case <-ctx.Done():
		return false
	}
}
