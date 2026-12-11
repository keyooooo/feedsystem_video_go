package worker

import (
	"context"
	"errors"
	"feedsystem_video_go/internal/search"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

type fakeSearchStore struct {
	docs      map[uint]search.VideoDoc
	snapshots []search.CounterPatch
}

func (f *fakeSearchStore) GetVideoDoc(_ context.Context, videoID uint) (*search.VideoDoc, bool, error) {
	doc, ok := f.docs[videoID]
	if !ok {
		return nil, false, nil
	}
	cp := doc
	return &cp, true, nil
}

func (f *fakeSearchStore) ListCounterSnapshotsAfter(_ context.Context, afterID uint, limit int) ([]search.CounterPatch, error) {
	out := make([]search.CounterPatch, 0, limit)
	for _, s := range f.snapshots {
		if s.ID > afterID {
			out = append(out, s)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

type fakeSearchIndexer struct {
	upserted     []search.VideoDoc
	deleted      []uint
	bulkCalls    [][]search.CounterPatch
	upsertErrs   []error
	ensureErrs   []error
	missingIDs   map[uint]bool
	ensureCalled int
}

func (f *fakeSearchIndexer) EnsureIndex(_ context.Context) error {
	f.ensureCalled++
	if len(f.ensureErrs) > 0 {
		err := f.ensureErrs[0]
		f.ensureErrs = f.ensureErrs[1:]
		return err
	}
	return nil
}

func (f *fakeSearchIndexer) UpsertVideo(_ context.Context, doc search.VideoDoc) error {
	if len(f.upsertErrs) > 0 {
		err := f.upsertErrs[0]
		f.upsertErrs = f.upsertErrs[1:]
		if err != nil {
			return err
		}
	}
	f.upserted = append(f.upserted, doc)
	return nil
}

func (f *fakeSearchIndexer) DeleteVideo(_ context.Context, videoID uint) error {
	f.deleted = append(f.deleted, videoID)
	return nil
}

func (f *fakeSearchIndexer) BulkUpdateCounters(_ context.Context, patches []search.CounterPatch) (search.BulkCounterResult, error) {
	cp := append([]search.CounterPatch(nil), patches...)
	f.bulkCalls = append(f.bulkCalls, cp)
	res := search.BulkCounterResult{
		UpdatedIDs: make([]uint, 0, len(patches)),
	}
	for _, p := range patches {
		if f.missingIDs[p.ID] {
			res.Missing++
			continue
		}
		res.Updated++
		res.UpdatedIDs = append(res.UpdatedIDs, p.ID)
	}
	return res, nil
}

type fakeAcknowledger struct {
	acked     int
	nacked    int
	requeued  bool
}

func (a *fakeAcknowledger) Ack(_ uint64, _ bool) error {
	a.acked++
	return nil
}
func (a *fakeAcknowledger) Nack(_ uint64, _ bool, requeue bool) error {
	a.nacked++
	a.requeued = requeue
	return nil
}
func (a *fakeAcknowledger) Reject(_ uint64, requeue bool) error {
	a.nacked++
	a.requeued = requeue
	return nil
}

func TestSearchSyncWorker_UpsertAndDelete(t *testing.T) {
	store := &fakeSearchStore{
		docs: map[uint]search.VideoDoc{
			10: {ID: 10, Title: "hello"},
		},
	}
	indexer := &fakeSearchIndexer{}
	w := NewSearchSyncWorker(nil, store, indexer, SearchIndexQueue)
	w.backoff = func(int) time.Duration { return time.Millisecond }

	if err := w.SyncVideo(context.Background(), 10); err != nil {
		t.Fatalf("SyncVideo existing failed: %v", err)
	}
	if len(indexer.upserted) != 1 || indexer.upserted[0].ID != 10 {
		t.Fatalf("expected upsert id=10, got %+v", indexer.upserted)
	}

	if err := w.SyncVideo(context.Background(), 99); err != nil {
		t.Fatalf("SyncVideo missing failed: %v", err)
	}
	if len(indexer.deleted) != 1 || indexer.deleted[0] != 99 {
		t.Fatalf("expected delete id=99, got %+v", indexer.deleted)
	}
}

func TestSearchSyncWorker_RetriesAndDeadLetters(t *testing.T) {
	store := &fakeSearchStore{
		docs: map[uint]search.VideoDoc{
			1: {ID: 1, Title: "retry-me"},
		},
	}

	// Succeeds on 2nd attempt -> Ack.
	indexer := &fakeSearchIndexer{
		upsertErrs: []error{errors.New("transient"), nil},
	}
	w := NewSearchSyncWorker(nil, store, indexer, SearchIndexQueue)
	w.backoff = func(int) time.Duration { return time.Millisecond }

	ack1 := &fakeAcknowledger{}
	w.handleDelivery(context.Background(), amqp.Delivery{
		Acknowledger: ack1,
		Body:         []byte(`{"video_id":1}`),
	})
	if ack1.acked != 1 || ack1.nacked != 0 {
		t.Fatalf("expected 1 ack on retry success, got ack=%d nack=%d", ack1.acked, ack1.nacked)
	}

	// Fails all 4 attempts (initial + 3 retries) -> Nack(requeue=false) to DLX.
	indexerFail := &fakeSearchIndexer{
		upsertErrs: []error{errors.New("e1"), errors.New("e2"), errors.New("e3"), errors.New("e4")},
	}
	wFail := NewSearchSyncWorker(nil, store, indexerFail, SearchIndexQueue)
	wFail.backoff = func(int) time.Duration { return time.Millisecond }

	ack2 := &fakeAcknowledger{}
	wFail.handleDelivery(context.Background(), amqp.Delivery{
		Acknowledger: ack2,
		Body:         []byte(`{"video_id":1}`),
	})
	if ack2.nacked != 1 || ack2.requeued {
		t.Fatalf("expected dead-letter Nack(requeue=false), got nack=%d requeued=%v", ack2.nacked, ack2.requeued)
	}
}

func TestCounterSyncLoop_OnlySendsChangedRows(t *testing.T) {
	store := &fakeSearchStore{
		snapshots: []search.CounterPatch{
			{ID: 1, LikesCount: 5, Popularity: 10},
			{ID: 2, LikesCount: 3, Popularity: 6},
		},
	}
	indexer := &fakeSearchIndexer{}
	loop := NewCounterSyncLoop(store, indexer, 500)

	// Tick 1: initial sync pushes both rows.
	updated, _, err := loop.SyncOnce(context.Background())
	if err != nil || updated != 2 || len(indexer.bulkCalls) != 1 {
		t.Fatalf("tick 1: updated=%d calls=%d err=%v", updated, len(indexer.bulkCalls), err)
	}

	// Tick 2: nothing changed -> zero ES bulk calls.
	updated, _, err = loop.SyncOnce(context.Background())
	if err != nil || updated != 0 || len(indexer.bulkCalls) != 1 {
		t.Fatalf("tick 2 should skip unchanged rows: updated=%d calls=%d err=%v", updated, len(indexer.bulkCalls), err)
	}

	// Tick 3: only video 2 changed, video 1 removed -> only video 2 sent, video 1 pruned.
	store.snapshots = []search.CounterPatch{
		{ID: 2, LikesCount: 4, Popularity: 7},
	}
	updated, _, err = loop.SyncOnce(context.Background())
	if err != nil || updated != 1 || len(indexer.bulkCalls) != 2 || len(indexer.bulkCalls[1]) != 1 || indexer.bulkCalls[1][0].ID != 2 {
		t.Fatalf("tick 3 should only sync changed id=2: updated=%d calls=%+v err=%v", updated, indexer.bulkCalls, err)
	}
	if _, stillTracked := loop.lastSynced[1]; stillTracked {
		t.Fatalf("expected deleted video 1 to be pruned from lastSynced")
	}
}

func TestCounterSyncLoop_Retries404MissingDocsOnNextTick(t *testing.T) {
	store := &fakeSearchStore{
		snapshots: []search.CounterPatch{
			{ID: 1, LikesCount: 5, Popularity: 10},
			{ID: 2, LikesCount: 3, Popularity: 6},
		},
	}
	indexer := &fakeSearchIndexer{
		missingIDs: map[uint]bool{2: true},
	}
	loop := NewCounterSyncLoop(store, indexer, 500)

	// Tick 1: video 1 succeeds, video 2 returns 404 (not yet indexed).
	updated, missing, err := loop.SyncOnce(context.Background())
	if err != nil || updated != 1 || missing != 1 {
		t.Fatalf("tick 1: updated=%d missing=%d err=%v", updated, missing, err)
	}
	if _, ok := loop.lastSynced[2]; ok {
		t.Fatalf("missing video 2 must NOT be recorded in lastSynced")
	}

	// Video 2 lands in ES; tick 2 retries ONLY video 2 (video 1 stays skipped).
	delete(indexer.missingIDs, 2)
	updated, missing, err = loop.SyncOnce(context.Background())
	if err != nil || updated != 1 || missing != 0 {
		t.Fatalf("tick 2: updated=%d missing=%d err=%v", updated, missing, err)
	}
	if len(indexer.bulkCalls) != 2 || len(indexer.bulkCalls[1]) != 1 || indexer.bulkCalls[1][0].ID != 2 {
		t.Fatalf("expected tick 2 to retry only video 2, got %+v", indexer.bulkCalls)
	}
}

func TestSearchSyncWorker_LazilyRetriesEnsureIndexOnSlowStart(t *testing.T) {
	store := &fakeSearchStore{
		docs: map[uint]search.VideoDoc{
			10: {ID: 10, Title: "slow-start"},
		},
	}
	indexer := &fakeSearchIndexer{
		ensureErrs: []error{errors.New("es booting"), nil},
	}
	w := NewSearchSyncWorker(nil, store, indexer, SearchIndexQueue)

	if err := w.SyncVideo(context.Background(), 10); err == nil {
		t.Fatalf("expected first SyncVideo to fail while EnsureIndex fails")
	}
	if len(indexer.upserted) != 0 {
		t.Fatalf("must not upsert before EnsureIndex succeeds")
	}
	if err := w.SyncVideo(context.Background(), 10); err != nil {
		t.Fatalf("expected second SyncVideo to succeed after EnsureIndex recovers: %v", err)
	}
	if len(indexer.upserted) != 1 || indexer.ensureCalled != 2 {
		t.Fatalf("expected 1 upsert and 2 EnsureIndex calls, got upserted=%d ensure=%d", len(indexer.upserted), indexer.ensureCalled)
	}
}
