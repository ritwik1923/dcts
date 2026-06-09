// Package scheduler runs per-asset analyses with a bounded worker pool and coalesces
// repeated triggers: while an asset is in flight, new windows only re-mark it dirty,
// so it re-runs once with the freshest state. This caps work at one in-flight cycle
// per asset (docs/phase1/ai-react.md §5, control-flow.md §3).
package scheduler

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// Analyzer is the work the scheduler dispatches (DIP — the optimizer implements it).
type Analyzer interface {
	Analyze(ctx context.Context, assetID string)
}

type Scheduler struct {
	analyzer Analyzer
	poll     time.Duration
	log      *slog.Logger

	sem  chan struct{} // worker-pool size
	wake chan struct{} // nudge the loop when something becomes dirty

	mu       sync.Mutex
	dirty    map[string]struct{}
	inflight map[string]struct{}
}

func New(a Analyzer, workers int, poll time.Duration, log *slog.Logger) *Scheduler {
	if workers < 1 {
		workers = 1
	}
	return &Scheduler{
		analyzer: a, poll: poll, log: log,
		sem:      make(chan struct{}, workers),
		wake:     make(chan struct{}, 1),
		dirty:    map[string]struct{}{},
		inflight: map[string]struct{}{},
	}
}

// MarkDirty flags an asset for (re-)analysis; safe to call from the projector.
func (s *Scheduler) MarkDirty(assetID string) {
	s.mu.Lock()
	s.dirty[assetID] = struct{}{}
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run blocks until ctx is cancelled, dispatching dirty assets as workers free up.
func (s *Scheduler) Run(ctx context.Context) {
	t := time.NewTicker(s.poll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-t.C:
		}
		s.dispatch(ctx)
	}
}

func (s *Scheduler) dispatch(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for aid := range s.dirty {
		if _, busy := s.inflight[aid]; busy {
			continue
		}
		select {
		case s.sem <- struct{}{}: // claim a worker
		default:
			return // pool full; try again next tick
		}
		delete(s.dirty, aid)
		s.inflight[aid] = struct{}{}
		go s.work(ctx, aid)
	}
}

func (s *Scheduler) work(ctx context.Context, assetID string) {
	defer func() {
		<-s.sem
		s.mu.Lock()
		delete(s.inflight, assetID)
		_, again := s.dirty[assetID]
		s.mu.Unlock()
		if again { // coalesced re-run with fresh state
			select {
			case s.wake <- struct{}{}:
			default:
			}
		}
	}()
	s.analyzer.Analyze(ctx, assetID)
}

// Stats reports current pool occupancy for the health endpoint.
func (s *Scheduler) Stats() (active, queued int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.inflight), len(s.dirty)
}
