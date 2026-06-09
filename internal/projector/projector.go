// Package projector tails the events log and folds it into the twin — the Phase 1
// stand-in for a Kafka consumer (the EventStream seam). It orchestrates; the fold
// transaction lives in store (DRY). See docs/phase1/control-flow.md §2.
package projector

import (
	"context"
	"log/slog"
	"time"
)

// Folder is the narrow store dependency the projector needs (ISP).
type Folder interface {
	FoldBatch(ctx context.Context, batch, windowSize int) (int, []string, error)
	ResetProjection(ctx context.Context, fromEventID int64) error
}

type Projector struct {
	store      Folder
	onFull     func(assetID string) // coalesced hand-off to the scheduler
	poll       time.Duration
	batch      int
	windowSize int
	log        *slog.Logger
}

func New(store Folder, onFull func(string), poll time.Duration, batch, windowSize int, log *slog.Logger) *Projector {
	return &Projector{store: store, onFull: onFull, poll: poll,
		batch: batch, windowSize: windowSize, log: log}
}

// Run blocks until ctx is cancelled, polling the log and catching up when behind.
func (p *Projector) Run(ctx context.Context) {
	t := time.NewTimer(p.poll)
	defer t.Stop()
	for {
		folded := p.tick(ctx)
		if ctx.Err() != nil {
			return
		}
		if folded >= p.batch {
			continue // still behind — drain without sleeping
		}
		t.Reset(p.poll)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (p *Projector) tick(ctx context.Context) int {
	n, full, err := p.store.FoldBatch(ctx, p.batch, p.windowSize)
	if err != nil {
		if ctx.Err() == nil {
			p.log.Error("fold batch failed", "err", err)
		}
		return 0
	}
	for _, aid := range full {
		p.onFull(aid)
	}
	return n
}

// Replay rebuilds the twin from history, then returns the count of events re-folded.
func (p *Projector) Replay(ctx context.Context, fromEventID int64) (int, error) {
	if err := p.store.ResetProjection(ctx, fromEventID); err != nil {
		return 0, err
	}
	total := 0
	for {
		n, _, err := p.store.FoldBatch(ctx, p.batch, p.windowSize)
		if err != nil {
			return total, err
		}
		total += n
		if n == 0 {
			return total, nil
		}
	}
}
