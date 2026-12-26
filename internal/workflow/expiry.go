package workflow

import (
	"context"
	"log/slog"
	"strings"
	"time"
)

// ProcessRunNodeType is the graph node type every process run record is filed as.
const ProcessRunNodeType = "process-run"

const expiryInterval = time.Hour

// RunNode is one run record node as listed for expiry, without its content.
type RunNode struct {
	ID      int64
	Type    string
	Name    string
	Root    int64
	Created time.Time
}

// ExpiryStore lists the run record nodes created before a time and deletes one of them; deleting an absent node succeeds.
type ExpiryStore interface {
	ListExpiredProcessRuns(ctx context.Context, root int64, before time.Time) ([]RunNode, error)
	DeleteProcessRun(ctx context.Context, id int64) error
}

// StartExpiry deletes the run records older than retention from store, now and then every hour, until Close.
func (r *Runs) StartExpiry(store ExpiryStore, retention time.Duration) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	r.stopExpiry = func() {
		cancel()
		<-done
	}
	go func() {
		defer close(done)
		ticker := time.NewTicker(expiryInterval)
		defer ticker.Stop()
		for {
			r.expire(ctx, store, retention)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (r *Runs) expire(ctx context.Context, store ExpiryStore, retention time.Duration) {
	before := time.Now().Add(-retention)
	nodes, err := store.ListExpiredProcessRuns(ctx, r.root, before)
	if err != nil {
		if ctx.Err() == nil {
			r.logger.Warn("expired run records not listed", "retention", retention)
		}
		return
	}
	var deleted, failed int
	for _, node := range nodes {
		if ctx.Err() != nil {
			break
		}
		id, ok := r.expiredRunID(node, before)
		if !ok {
			failed++
			continue
		}
		if _, held := r.held.Load(id); held {
			continue
		}
		switch err := store.DeleteProcessRun(ctx, node.ID); {
		case err == nil:
			deleted++
		case ctx.Err() == nil:
			failed++
		}
	}
	if deleted == 0 && failed == 0 {
		return
	}
	level := slog.LevelInfo
	if failed > 0 {
		level = slog.LevelWarn
	}
	r.logger.Log(context.Background(), level, "run records expired", "deleted", deleted, "failed", failed, "retention", retention)
}

func (r *Runs) expiredRunID(node RunNode, before time.Time) (string, bool) {
	id, named := strings.CutPrefix(node.Name, runNamePrefix)
	return id, named && ValidRunID(id) && node.Type == ProcessRunNodeType && node.Root == r.root && !node.Created.IsZero() && node.Created.Before(before)
}
