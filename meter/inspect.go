package meter

import (
	"context"
	"errors"
	"runtime/trace"
	"slices"

	"github.com/corrupt952/oboro"
)

type activeTrace struct {
	ctx context.Context
	seq uint64
}

func BindTrace(fn oboro.Function, r *Recorder) func(context.Context, ...any) ([]oboro.Value, error) {
	if r == nil {
		return fn.CallContext
	}
	return func(ctx context.Context, args ...any) ([]oboro.Value, error) {
		prev := r.active
		defer func() { r.active = prev }()
		r.active = activeTrace{}
		s := r.start()
		traced := s.sequence != 0 && trace.IsEnabled()
		if traced {
			if ctx == nil {
				ctx = context.Background()
			}
			var task *trace.Task
			ctx, task = trace.NewTask(ctx, "oboro.lua")
			defer task.End()
			trace.Logf(ctx, "oboro.start", "seq=%d", s.sequence)
			r.active = activeTrace{ctx: ctx, seq: s.sequence}
		}
		v, err := fn.CallContext(ctx, args...)
		r.active = activeTrace{}
		if traced && err != nil {
			line := 0
			if e, ok := err.(*oboro.Error); ok {
				line = e.Line()
			}
			trace.Logf(ctx, "oboro.failure", "seq=%d reason=%s line=%d", s.sequence, failureReason(err), line)
		}
		r.finish(ctx, s, err != nil)
		return v, err
	}
}

func failureReason(err error) string {
	switch {
	case errors.Is(err, oboro.ErrStepLimit):
		return "steps"
	case errors.Is(err, oboro.ErrMemoryLimit):
		return "memory"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	case errors.Is(err, context.Canceled):
		return "canceled"
	default:
		return "error"
	}
}

func TraceHost(fn oboro.GoFn, r *Recorder) oboro.GoFn {
	if r == nil {
		return fn
	}
	return func(L *oboro.Thread) int {
		ctx, seq := r.active.ctx, r.active.seq
		if seq == 0 {
			return fn(L)
		}
		defer trace.StartRegion(ctx, "oboro.host").End()
		var buf [8]oboro.Frame
		for i, f := range buf[:oboro.Frames(L.State(), buf[:])] {
			if f.Kind == oboro.KLuaFn {
				trace.Logf(ctx, "oboro.caller", "seq=%d level=%d def=%d line=%d pc=%d op=%s", seq, i, f.LineDefined, f.Line, f.PC, f.Op)
			}
		}
		return fn(L)
	}
}

func TraceMemory(ctx context.Context, g *oboro.State) {
	if !trace.IsEnabled() || g == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	trace.Logf(ctx, "oboro.memory", "live_bytes=%d", g.UsedMemory())
}

type History struct {
	recent [256]oboro.Frame
	stack  [8]oboro.Frame
	depth  int
	count  uint64
}

func (h *History) Record(g *oboro.State) {
	n := oboro.Frames(g, h.stack[:])
	if n == 0 {
		return
	}
	if n < h.depth {
		clear(h.stack[n:h.depth])
	}
	h.depth = n
	h.recent[h.count%uint64(len(h.recent))] = h.stack[0]
	h.count++
}

func (h *History) Count() uint64 { return h.count }

func (h *History) Stack() []oboro.Frame {
	return slices.Clone(h.stack[:h.depth])
}

func (h *History) Recent() []oboro.Frame {
	return recent(h.recent[:], h.count)
}
