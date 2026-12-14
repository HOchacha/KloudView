package spool

import (
	"log/slog"
	"math/rand/v2"
	"time"
)

// ReplayPerTick is the most kept requests one tick resends. A tick sends four
// live requests at most, so a backlog drains several times faster than it
// grew, while forty agents coming back at once ask the server for a few
// times their usual load rather than a day's worth each.
const ReplayPerTick = 30

// ReplayJitter is the longest an agent waits, once the server answers again,
// before it starts resending: agents that lost the server together should not
// all come back in the same second.
const ReplayJitter = 30 * time.Second

// dropReportInterval spaces out the warnings about requests given up on, so a
// spool that stays full says so every few minutes, not every tick.
const dropReportInterval = 5 * time.Minute

// Outbox sends each tick's metric requests, keeps the ones the server did not
// take, and resends what it kept, oldest first, once the server takes live
// requests again. Live requests go first, so the present is never queued
// behind the past.
type Outbox struct {
	// Spool is nil when nothing can be kept: live requests still go out.
	Spool *Spool
	// Send delivers one request.
	Send func(Request) error
	// Retryable says whether a failed request could pass if sent again.
	Retryable func(error) bool
	now       func() time.Time
	jitter    func() time.Duration
	perTick   int

	replaying     bool
	replayAt      time.Time
	reportedDrops Drops
	reportedAt    time.Time
	keepFailed    bool
}

func NewOutbox(spool *Spool, send func(Request) error, retryable func(error) bool) *Outbox {
	return &Outbox{Spool: spool, Send: send, Retryable: retryable, now: time.Now, perTick: ReplayPerTick,
		jitter: func() time.Duration { return rand.N(ReplayJitter) }}
}

// Ship sends this tick's live requests, then, if they all got through, part of
// the backlog.
func (o *Outbox) Ship(live []Request) {
	down := false
	for _, request := range live {
		// After one failure the server is taken to be away for the rest of
		// the tick, so an unreachable one costs a single timeout, not four.
		if !down {
			err := o.Send(request)
			if err == nil {
				continue
			}
			if !o.Retryable(err) {
				slog.Warn("metric rejected", "stream", request.Stream, "error", err)
				continue
			}
			slog.Warn("metric failed", "stream", request.Stream, "error", err)
			down = true
		}
		o.keep(request)
	}
	if !down && len(live) > 0 {
		o.replay()
	} else {
		o.replaying = false
	}
	o.reportDrops()
}

func (o *Outbox) keep(request Request) {
	if o.Spool == nil {
		return
	}
	if err := o.Spool.Add(request); err != nil {
		if !o.keepFailed {
			slog.Warn("metric spool write failed; the request is lost", "error", err)
			o.keepFailed = true
		}
		return
	}
	o.keepFailed = false
}

func (o *Outbox) replay() {
	if o.Spool == nil || o.Spool.Len() == 0 {
		return
	}
	now := o.now()
	if !o.replaying {
		o.replaying = true
		o.replayAt = now.Add(o.jitter())
		slog.Info("server reachable, resending kept metrics", "requests", o.Spool.Len(), "bytes", o.Spool.Bytes(), "after", o.replayAt.Sub(now).Round(time.Second))
	}
	if now.Before(o.replayAt) {
		return
	}
	for range o.perTick {
		request, ok := o.Spool.Peek()
		if !ok {
			break
		}
		err := o.Send(request)
		if err == nil {
			o.Spool.Pop()
			continue
		}
		if !o.Retryable(err) {
			slog.Warn("kept metric rejected", "stream", request.Stream, "at", request.At, "error", err)
			o.Spool.Reject()
			continue
		}
		o.replaying = false
		return
	}
	if o.Spool.Len() == 0 {
		slog.Info("kept metrics all resent")
	}
}

func (o *Outbox) reportDrops() {
	if o.Spool == nil {
		return
	}
	drops := o.Spool.Drops()
	if drops == o.reportedDrops || o.now().Sub(o.reportedAt) < dropReportInterval {
		return
	}
	slog.Warn("metric spool dropped requests", "full", drops.Full, "expired", drops.Expired, "corrupt", drops.Corrupt, "rejected", drops.Rejected, "kept", o.Spool.Len(), "bytes", o.Spool.Bytes())
	o.reportedDrops = drops
	o.reportedAt = o.now()
}
