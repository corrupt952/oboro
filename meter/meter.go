// Package meter measures sampled Lua calls from Go with optional execution trace logging.
package meter

import (
	"context"
	"runtime/trace"
	"time"

	"github.com/corrupt952/oboro"
)

// Event records one sampled Lua call.
type Event struct {
	Sequence uint64
	Elapsed  time.Duration
	Failed   bool
}

// Stats holds cumulative counts for a Recorder.
type Stats struct {
	Calls   uint64
	Errors  uint64
	Samples uint64
}

// Recorder counts calls and retains the most recent 256 sampled events.
// A Recorder is not safe for concurrent use by multiple goroutines.
type Recorder struct {
	Every uint64
	Clock func() time.Time
	Emit  func(context.Context, Event)

	stats  Stats
	recent [256]Event
	active activeTrace
}

// Bind wraps fn.Call to record calls into r. A nil r returns fn.Call directly.
func Bind(fn oboro.Function, r *Recorder) func(...any) ([]oboro.Value, error) {
	if r == nil {
		return fn.Call
	}
	return func(args ...any) ([]oboro.Value, error) {
		s := r.start()
		values, err := fn.Call(args...)
		r.finish(context.Background(), s, err != nil)
		return values, err
	}
}

// BindContext wraps fn.CallContext to record calls into r. A nil r returns fn.CallContext directly.
func BindContext(fn oboro.Function, r *Recorder) func(context.Context, ...any) ([]oboro.Value, error) {
	if r == nil {
		return fn.CallContext
	}
	return func(ctx context.Context, args ...any) ([]oboro.Value, error) {
		s := r.start()
		values, err := fn.CallContext(ctx, args...)
		r.finish(ctx, s, err != nil)
		return values, err
	}
}

// Stats returns cumulative call, error, and sample counts.
func (r *Recorder) Stats() Stats {
	if r == nil {
		return Stats{}
	}
	return r.stats
}

// Recent returns a copy of up to the last 256 sampled events in completion order.
func (r *Recorder) Recent() []Event {
	if r == nil || r.stats.Samples == 0 {
		return nil
	}
	return recent(r.recent[:], r.stats.Samples)
}

func recent[T any](ring []T, count uint64) []T {
	n := min(count, uint64(len(ring)))
	first := (count - n) % uint64(len(ring))
	out := make([]T, n)
	k := copy(out, ring[first:])
	copy(out[k:], ring[:])
	return out
}

type sample struct {
	sequence uint64
	start    time.Time
}

func (r *Recorder) now() time.Time {
	if r.Clock != nil {
		return r.Clock()
	}
	return time.Now()
}

func (r *Recorder) start() sample {
	r.stats.Calls++
	if n := r.Every; n > 1 {
		if n&(n-1) == 0 {
			if r.stats.Calls&(n-1) != 0 {
				return sample{}
			}
		} else if r.stats.Calls%n != 0 {
			return sample{}
		}
	}
	return sample{sequence: r.stats.Calls, start: r.now()}
}

func (r *Recorder) finish(ctx context.Context, s sample, failed bool) {
	if failed {
		r.stats.Errors++
	}
	if s.sequence == 0 {
		return
	}
	e := Event{Sequence: s.sequence, Elapsed: r.now().Sub(s.start), Failed: failed}
	r.recent[r.stats.Samples%uint64(len(r.recent))] = e
	r.stats.Samples++
	if r.Emit != nil {
		if ctx == nil {
			ctx = context.Background()
		}
		r.Emit(ctx, e)
	}
}

// Trace logs e to an active Go execution trace as an "oboro.call" event.
func Trace(ctx context.Context, e Event) {
	if !trace.IsEnabled() {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	trace.Logf(ctx, "oboro.call", "seq=%d ns=%d failed=%t", e.Sequence, e.Elapsed.Nanoseconds(), e.Failed)
}
