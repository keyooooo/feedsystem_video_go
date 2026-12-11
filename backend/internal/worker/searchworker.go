package worker

import (
	"context"
	"encoding/json"
	"errors"
	"feedsystem_video_go/internal/middleware/rabbitmq"
	"feedsystem_video_go/internal/search"
	"log"
	"sync/atomic"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	SearchTimelineExchange = "video.timeline.events"
	SearchIndexQueue       = "video.search.index.queue"
	SearchIndexBindingKey  = "video.timeline.*"
)

// SearchIndexer abstracts Elasticsearch document writes for SearchSyncWorker and CounterSyncLoop.
type SearchIndexer interface {
	EnsureIndex(ctx context.Context) error
	UpsertVideo(ctx context.Context, doc search.VideoDoc) error
	DeleteVideo(ctx context.Context, videoID uint) error
	BulkUpdateCounters(ctx context.Context, patches []search.CounterPatch) (search.BulkCounterResult, error)
}

// SearchDocStore abstracts MySQL reads needed to build ES documents and counter diffs.
type SearchDocStore interface {
	GetVideoDoc(ctx context.Context, videoID uint) (*search.VideoDoc, bool, error)
	ListCounterSnapshotsAfter(ctx context.Context, afterID uint, limit int) ([]search.CounterPatch, error)
}

// SearchSyncWorker consumes video publish events from RabbitMQ and idempotently syncs ES.
type SearchSyncWorker struct {
	ch           *amqp.Channel
	store        SearchDocStore
	indexer      SearchIndexer
	queue        string
	backoff      func(attempt int) time.Duration
	indexEnsured atomic.Bool
}

func NewSearchSyncWorker(ch *amqp.Channel, store SearchDocStore, indexer SearchIndexer, queue string) *SearchSyncWorker {
	return &SearchSyncWorker{
		ch:      ch,
		store:   store,
		indexer: indexer,
		queue:   queue,
		backoff: func(attempt int) time.Duration {
			return time.Duration(1<<uint(attempt)) * time.Second
		},
	}
}

func (w *SearchSyncWorker) Run(ctx context.Context) error {
	if w == nil || w.ch == nil || w.store == nil || w.indexer == nil {
		return errors.New("search sync worker is not initialized")
	}
	if w.queue == "" {
		return errors.New("queue is required")
	}

	deliveries, err := w.ch.Consume(w.queue, "", false, false, false, false, nil)
	if err != nil {
		return err
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case d, ok := <-deliveries:
			if !ok {
				return errors.New("deliveries channel closed")
			}
			w.handleDelivery(ctx, d)
		}
	}
}

func (w *SearchSyncWorker) handleDelivery(ctx context.Context, d amqp.Delivery) {
	var evt rabbitmq.TimelineEvent
	if err := json.Unmarshal(d.Body, &evt); err != nil {
		log.Printf("search worker: invalid timeline event JSON, discarding: %v", err)
		_ = d.Ack(false)
		return
	}
	if evt.VideoID == 0 {
		_ = d.Ack(false)
		return
	}

	const maxRetries = 3
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if ctx.Err() != nil {
			_ = d.Nack(false, true)
			return
		}
		if err := w.SyncVideo(ctx, evt.VideoID); err != nil {
			if attempt >= maxRetries {
				log.Printf("search worker: video %d failed after %d retries, dead-lettering: %v", evt.VideoID, maxRetries, err)
				_ = d.Nack(false, false)
				return
			}
			wait := w.backoff(attempt)
			log.Printf("search worker: sync video %d failed, retrying in %v (%d/%d): %v", evt.VideoID, wait, attempt+1, maxRetries, err)
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				_ = d.Nack(false, true)
				return
			case <-timer.C:
			}
			continue
		}
		_ = d.Ack(false)
		return
	}
}

// SyncVideo loads the latest video + tags from MySQL and upserts (or deletes if removed) in ES.
// It lazily retries EnsureIndex before the first write so ES slow-start never auto-creates a concrete index.
func (w *SearchSyncWorker) SyncVideo(ctx context.Context, videoID uint) error {
	if !w.indexEnsured.Load() {
		if err := w.indexer.EnsureIndex(ctx); err != nil {
			return err
		}
		w.indexEnsured.Store(true)
	}
	doc, found, err := w.store.GetVideoDoc(ctx, videoID)
	if err != nil {
		return err
	}
	if !found {
		return w.indexer.DeleteVideo(ctx, videoID)
	}
	return w.indexer.UpsertVideo(ctx, *doc)
}

// CounterSyncLoop periodically scans MySQL video counters and sends ES _bulk partial updates
// ONLY for videos whose likes_count or popularity changed since the last sync tick.
type CounterSyncLoop struct {
	store        SearchDocStore
	indexer      SearchIndexer
	batchSize    int
	lastSynced   map[uint][2]int64
	indexEnsured atomic.Bool
}

func NewCounterSyncLoop(store SearchDocStore, indexer SearchIndexer, batchSize int) *CounterSyncLoop {
	if batchSize <= 0 {
		batchSize = 500
	}
	return &CounterSyncLoop{
		store:      store,
		indexer:    indexer,
		batchSize:  batchSize,
		lastSynced: make(map[uint][2]int64),
	}
}

// Run executes SyncOnce on a fixed interval until ctx is canceled.
func (l *CounterSyncLoop) Run(ctx context.Context, interval time.Duration) {
	if l == nil || l.store == nil || l.indexer == nil {
		return
	}
	if interval <= 0 {
		interval = 30 * time.Second
	}

	// Best-effort initial catch-up tick (SyncOnce lazily ensures the index alias first).
	if updated, missing, err := l.SyncOnce(ctx); err != nil {
		log.Printf("search counter sync: initial tick failed: %v", err)
	} else if updated > 0 || missing > 0 {
		log.Printf("search counter sync: initial tick updated=%d missing=%d", updated, missing)
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			updated, missing, err := l.SyncOnce(ctx)
			if err != nil {
				log.Printf("search counter sync: tick failed: %v", err)
				continue
			}
			if updated > 0 || missing > 0 {
				log.Printf("search counter sync: updated=%d missing=%d", updated, missing)
			}
		}
	}
}

// SyncOnce scans MySQL in ID order, computes counter diffs against lastSynced, and bulk-updates changed rows.
// Only documents that returned 2xx are recorded in lastSynced; 404/missing docs are retried on later ticks.
func (l *CounterSyncLoop) SyncOnce(ctx context.Context) (totalUpdated int, totalMissing int, err error) {
	if l == nil || l.store == nil || l.indexer == nil {
		return 0, 0, errors.New("counter sync loop is not initialized")
	}
	if !l.indexEnsured.Load() {
		if err := l.indexer.EnsureIndex(ctx); err != nil {
			return 0, 0, err
		}
		l.indexEnsured.Store(true)
	}

	var afterID uint
	seen := make(map[uint]struct{}, len(l.lastSynced))

	for {
		if ctx.Err() != nil {
			return totalUpdated, totalMissing, ctx.Err()
		}
		batch, err := l.store.ListCounterSnapshotsAfter(ctx, afterID, l.batchSize)
		if err != nil {
			return totalUpdated, totalMissing, err
		}
		if len(batch) == 0 {
			break
		}
		afterID = batch[len(batch)-1].ID

		changed := make([]search.CounterPatch, 0, len(batch))
		patchByID := make(map[uint][2]int64, len(batch))
		for _, p := range batch {
			seen[p.ID] = struct{}{}
			cur := [2]int64{p.LikesCount, p.Popularity}
			if prev, ok := l.lastSynced[p.ID]; !ok || prev != cur {
				changed = append(changed, p)
				patchByID[p.ID] = cur
			}
		}

		if len(changed) > 0 {
			res, err := l.indexer.BulkUpdateCounters(ctx, changed)
			totalUpdated += res.Updated
			totalMissing += res.Missing
			for _, id := range res.UpdatedIDs {
				if cur, ok := patchByID[id]; ok {
					l.lastSynced[id] = cur
				}
			}
			if err != nil {
				return totalUpdated, totalMissing, err
			}
		}

		if len(batch) < l.batchSize {
			break
		}
	}

	// Prune deleted video IDs so lastSynced stays bounded.
	for id := range l.lastSynced {
		if _, ok := seen[id]; !ok {
			delete(l.lastSynced, id)
		}
	}
	return totalUpdated, totalMissing, nil
}
