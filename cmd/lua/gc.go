package main

import (
	"os"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
)

const heapFloor = 16 << 20

type gcTuner struct {
	pct int
	s   [1]metrics.Sample
}

type gcSentinel struct{ t *gcTuner }

func tuneGC() {
	if os.Getenv("GOGC") != "" || os.Getenv("GOMEMLIMIT") != "" {
		return
	}
	t := &gcTuner{pct: heapFloor / (4 << 20) * 100}
	t.s[0].Name = "/gc/heap/live:bytes"
	debug.SetGCPercent(t.pct)
	runtime.SetFinalizer(&gcSentinel{t}, (*gcSentinel).after)
}

func (s *gcSentinel) after() {
	t := s.t
	metrics.Read(t.s[:])
	live := t.s[0].Value.Uint64()
	pct := heapFloor / (4 << 20) * 100
	for pct > 100 && live+live*uint64(pct)/100 > heapFloor && live > 4<<20 {
		pct /= 2
	}
	pct = max(pct, 100)
	if pct != t.pct {
		t.pct = pct
		debug.SetGCPercent(pct)
	}
	runtime.SetFinalizer(s, (*gcSentinel).after)
}
