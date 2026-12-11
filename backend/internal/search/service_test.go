package search

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

type fakeEngine struct {
	fn func(ctx context.Context, req SearchVideosRequest, anchorMs int64, searchAfter []any) (*SearchVideosResponse, error)
}

func (f *fakeEngine) Search(ctx context.Context, req SearchVideosRequest, anchorMs int64, searchAfter []any) (*SearchVideosResponse, error) {
	return f.fn(ctx, req, anchorMs, searchAfter)
}

type fakeFallbackRepo struct {
	searchFn func(ctx context.Context, req SearchVideosRequest, cur *Cursor) (*SearchVideosResponse, error)
	counts   map[uint]CounterPatch
}

func (f *fakeFallbackRepo) SearchFallback(ctx context.Context, req SearchVideosRequest, cur *Cursor) (*SearchVideosResponse, error) {
	if f.searchFn != nil {
		return f.searchFn(ctx, req, cur)
	}
	return &SearchVideosResponse{
		Items:  []SearchVideoItem{},
		Facets: SearchFacets{Tags: []TagFacet{}},
		Engine: EngineMySQL,
	}, nil
}

func (f *fakeFallbackRepo) BatchGetLiveCounts(_ context.Context, _ []uint) (map[uint]CounterPatch, error) {
	if f.counts == nil {
		return map[uint]CounterPatch{}, nil
	}
	return f.counts, nil
}

type fakeLikeLookup struct {
	liked map[uint]bool
}

func (f *fakeLikeLookup) BatchGetLiked(_ context.Context, _ []uint, _ uint) (map[uint]bool, error) {
	return f.liked, nil
}

func TestService_HydratesCountsAndLikesAndPreservesAnchor(t *testing.T) {
	var seenAnchor int64
	var seenAfter []any

	eng := &fakeEngine{
		fn: func(_ context.Context, _ SearchVideosRequest, anchorMs int64, searchAfter []any) (*SearchVideosResponse, error) {
			seenAnchor = anchorMs
			seenAfter = searchAfter
			return &SearchVideosResponse{
				Items: []SearchVideoItem{
					{ID: 10, Title: "Go", LikesCount: 1, Popularity: 2},
				},
				Total:  1,
				Engine: EngineElasticsearch,
			}, nil
		},
	}
	repo := &fakeFallbackRepo{
		counts: map[uint]CounterPatch{
			10: {ID: 10, LikesCount: 99, Popularity: 150},
		},
	}
	likes := &fakeLikeLookup{liked: map[uint]bool{10: true}}

	svc := NewService(eng, repo, likes)
	svc.now = func() time.Time { return time.UnixMilli(1730000999000) }

	// Page 2 with fixed anchor from Page 1.
	page1Anchor := int64(1730000111000)
	cursor := EncodeCursor(Cursor{
		Engine:      EngineElasticsearch,
		Sort:        SortRelevance,
		AnchorMs:    page1Anchor,
		SearchAfter: []any{8.5, float64(20)},
		LastID:      20,
	})

	resp, err := svc.SearchVideos(context.Background(), SearchVideosRequest{
		Query:  "Go",
		Sort:   SortRelevance,
		Cursor: cursor,
	}, 7)
	if err != nil {
		t.Fatalf("SearchVideos failed: %v", err)
	}
	if seenAnchor != page1Anchor {
		t.Fatalf("expected anchor %d to be preserved across pages, got %d", page1Anchor, seenAnchor)
	}
	if len(seenAfter) != 2 {
		t.Fatalf("expected search_after to be forwarded, got %v", seenAfter)
	}
	if resp.Items[0].LikesCount != 99 || resp.Items[0].Popularity != 150 || !resp.Items[0].IsLiked {
		t.Fatalf("expected hydrated counts and is_liked, got %+v", resp.Items[0])
	}
}

func TestService_FallbackOnESFailureAndCursorConflict(t *testing.T) {
	eng := &fakeEngine{
		fn: func(_ context.Context, _ SearchVideosRequest, _ int64, _ []any) (*SearchVideosResponse, error) {
			return nil, errors.New("connection refused")
		},
	}
	var fallbackCursor *Cursor
	repo := &fakeFallbackRepo{
		searchFn: func(_ context.Context, _ SearchVideosRequest, cur *Cursor) (*SearchVideosResponse, error) {
			fallbackCursor = cur
			return &SearchVideosResponse{
				Items:  []SearchVideoItem{{ID: 5, Title: "fallback"}},
				Total:  1,
				Engine: EngineMySQL,
			}, nil
		},
	}
	svc := NewService(eng, repo, &fakeLikeLookup{})

	// Page 1 falls back cleanly with Degraded=true.
	resp, err := svc.SearchVideos(context.Background(), SearchVideosRequest{Query: "Go", Sort: SortRelevance}, 0)
	if err != nil {
		t.Fatalf("expected fallback success, got %v", err)
	}
	if resp.Engine != EngineMySQL || !resp.Degraded {
		t.Fatalf("expected mysql degraded response, got engine=%s degraded=%v", resp.Engine, resp.Degraded)
	}

	// Page 2 with latest cursor degrades seamlessly using keyset cursor.
	latestCursor := EncodeCursor(Cursor{
		Engine:       EngineElasticsearch,
		Sort:         SortLatest,
		SearchAfter:  []any{1730000000000, 42},
		CreateTimeMs: 1730000000000,
		LastID:       42,
	})
	resp, err = svc.SearchVideos(context.Background(), SearchVideosRequest{Sort: SortLatest, Cursor: latestCursor}, 0)
	if err != nil || !resp.Degraded || fallbackCursor == nil || fallbackCursor.LastID != 42 {
		t.Fatalf("expected seamless latest fallback, got resp=%+v cur=%+v err=%v", resp, fallbackCursor, err)
	}

	// Page 2 continuing a degraded MySQL relevance cursor keeps Degraded=true when ES is configured.
	mysqlRelCursor := EncodeCursor(Cursor{
		Engine: EngineMySQL,
		Sort:   SortRelevance,
		Offset: 12,
	})
	resp, err = svc.SearchVideos(context.Background(), SearchVideosRequest{Query: "Go", Sort: SortRelevance, Cursor: mysqlRelCursor}, 0)
	if err != nil || !resp.Degraded || resp.Engine != EngineMySQL {
		t.Fatalf("expected degraded=true on mysql relevance page 2 when ES configured, got resp=%+v err=%v", resp, err)
	}

	// Page 2 with ES relevance cursor returns ErrCursorConflict (409).
	relCursor := EncodeCursor(Cursor{
		Engine:      EngineElasticsearch,
		Sort:        SortRelevance,
		AnchorMs:    1730000000000,
		SearchAfter: []any{4.0, float64(42)},
		LastID:      42,
	})
	if _, err := svc.SearchVideos(context.Background(), SearchVideosRequest{Query: "Go", Sort: SortRelevance, Cursor: relCursor}, 0); !errors.Is(err, ErrCursorConflict) {
		t.Fatalf("expected ErrCursorConflict, got %v", err)
	}
}

func TestHandler_StatusCodes(t *testing.T) {
	gin.SetMode(gin.TestMode)

	eng := &fakeEngine{
		fn: func(_ context.Context, _ SearchVideosRequest, _ int64, _ []any) (*SearchVideosResponse, error) {
			return nil, errors.New("es down")
		},
	}
	svc := NewService(eng, &fakeFallbackRepo{}, &fakeLikeLookup{})
	h := NewHandler(svc)

	r := gin.New()
	r.POST("/search/videos", h.SearchVideos)

	// 400 on query too long
	longQuery, _ := json.Marshal(SearchVideosRequest{Query: strings.Repeat("中", 101)})
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/search/videos", bytes.NewReader(longQuery))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for long query, got %d (%s)", w.Code, w.Body.String())
	}

	// 400 on invalid sort
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/search/videos", strings.NewReader(`{"sort":"bogus"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid sort, got %d", w.Code)
	}

	// 409 on relevance cursor mid-pagination degradation
	relCur := EncodeCursor(Cursor{Engine: EngineElasticsearch, Sort: SortRelevance, SearchAfter: []any{1.0, float64(1)}, LastID: 1})
	body, _ := json.Marshal(SearchVideosRequest{Query: "go", Sort: SortRelevance, Cursor: relCur})
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/search/videos", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 for relevance cursor fallback, got %d (%s)", w.Code, w.Body.String())
	}
}
