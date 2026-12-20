package requestmoderation

import (
	"context"
	"math"
	"runtime/debug"
	"runtime/metrics"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// Moderation yields before the gateway's default 90% overload threshold.
// Recovery requires sustained headroom, not just a single low sample.
const memoryRecoveryDelay = 30 * time.Second

func (e *Engine) monitorMemory() {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-ticker.C:
			e.sampleMemory()
		}
	}
}

func (e *Engine) sampleMemory() {
	used, total, err := e.readMemory()
	// Respect GOMEMLIMIT as well as the host/container limit. Runtime memory
	// matches the Go soft-limit accounting (total minus released heap pages).
	samples := []metrics.Sample{{Name: "/memory/classes/total:bytes"}, {Name: "/memory/classes/heap/released:bytes"}}
	metrics.Read(samples)
	runtimeUsed := samples[0].Value.Uint64() - samples[1].Value.Uint64()
	limit := debug.SetMemoryLimit(-1)
	pauseAt, resumeAt := uint64(80), uint64(70)
	if config := common.GetPerformanceMonitorConfig(); config.Enabled && config.MemoryThreshold > 0 {
		pauseAt = uint64(min(80, max(1, config.MemoryThreshold-10)))
		resumeAt = uint64(max(0, int(pauseAt)-10))
	}
	pressure := err != nil || total == 0 || used >= total*pauseAt/100
	recovered := err == nil && total > 0 && used <= total*resumeAt/100
	headroom := uint64(0)
	if total*pauseAt/100 > used {
		headroom = total*pauseAt/100 - used
	}
	if limit > 0 && limit < math.MaxInt64 {
		softLimit := uint64(limit)
		pressure = pressure || runtimeUsed >= softLimit*pauseAt/100
		recovered = recovered && runtimeUsed <= softLimit*resumeAt/100
		runtimeHeadroom := uint64(0)
		if softLimit*pauseAt/100 > runtimeUsed {
			runtimeHeadroom = softLimit*pauseAt/100 - runtimeUsed
		}
		headroom = min(headroom, runtimeHeadroom)
	}
	e.memoryHeadroom.Store(int64(min(headroom, math.MaxInt64)))
	e.updateMemoryPressure(pressure, recovered, time.Now())
}

func (e *Engine) updateMemoryPressure(pressure, recovered bool, now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if pressure {
		e.memoryLowSince = time.Time{}
		if !e.memoryPaused.Swap(true) {
			e.cancelProcessing()
			e.Count("memory_paused", 1)
		}
		// Capture holds only a weak reference: draining releases queued bodies
		// even if the corresponding business response is still streaming.
		for {
			select {
			case item := <-e.queue:
				e.tasks--
				if item.snapshot != nil {
					e.releaseSnapshot(item.snapshot)
				}
				e.Count("dropped_memory_pressure", 1)
			default:
				return
			}
		}
	}
	if !e.memoryPaused.Load() || !recovered {
		e.memoryLowSince = time.Time{}
		return
	}
	if e.memoryLowSince.IsZero() {
		e.memoryLowSince = now
		return
	}
	if now.Sub(e.memoryLowSince) >= memoryRecoveryDelay && !e.stopping {
		e.processing, e.cancelProcessing = context.WithCancel(e.ctx)
		e.memoryPaused.Store(false)
		e.Count("memory_resumed", 1)
	}
}

func (e *Engine) processingContext() context.Context {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.processing
}

// releaseSnapshot requires e.mu. Only queued/in-flight events own references;
// a Capture may reuse a snapshot while it is live but never pins its memory.
func (e *Engine) releaseSnapshot(s *snapshot) {
	s.refs--
	if s.refs == 0 {
		e.bytes -= int64(len(s.bytes))
		s.bytes = nil
	}
}
