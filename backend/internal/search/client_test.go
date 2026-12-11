package search

import (
	"context"
	"encoding/json"
	"feedsystem_video_go/internal/config"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func newESTestServer(t *testing.T, handler http.HandlerFunc) (*Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Elastic v8 client checks X-Elastic-Product header.
		w.Header().Set("X-Elastic-Product", "Elasticsearch")
		w.Header().Set("Content-Type", "application/json")
		handler(w, r)
	}))
	t.Cleanup(srv.Close)

	client, err := NewClient(config.ElasticsearchConfig{
		Enabled:    true,
		Addresses:  []string{srv.URL},
		IndexAlias: "videos",
		TimeoutMs:  2000,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return client, srv
}

func TestNewClient_DisabledReturnsNil(t *testing.T) {
	client, err := NewClient(config.ElasticsearchConfig{Enabled: false})
	if err != nil || client != nil {
		t.Fatalf("expected (nil, nil), got (%v, %v)", client, err)
	}
	if _, err := NewClient(config.ElasticsearchConfig{Enabled: true}); err == nil {
		t.Fatalf("expected error when enabled with empty addresses")
	}
}

func TestClient_EnsureIndex_CreatesWithAtomicAliasAndHandlesRace(t *testing.T) {
	var createdBody string
	var headCalls atomic.Int32
	client, _ := newESTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodHead && r.URL.Path == "/_alias/videos":
			if headCalls.Add(1) == 1 {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPut && r.URL.Path == "/videos_v1":
			b, _ := io.ReadAll(r.Body)
			createdBody = string(b)
			// Simulate concurrent creator winning the race.
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"resource_already_exists_exception","reason":"already exists"}}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})

	if err := client.EnsureIndex(context.Background()); err != nil {
		t.Fatalf("EnsureIndex should tolerate race: %v", err)
	}
	for _, want := range []string{`"ik_max_word"`, `"ik_smart"`, `"aliases":{"videos":{}}`} {
		if !strings.Contains(createdBody, want) {
			t.Errorf("expected PUT /videos_v1 body to contain %s, got: %s", want, createdBody)
		}
	}
}

func TestClient_SwapAlias_FirstTimeAndSwap(t *testing.T) {
	var aliasPayload string
	existing := false

	client, _ := newESTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/_alias/videos":
			if !existing {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"alias [videos] missing"}`))
				return
			}
			_, _ = w.Write([]byte(`{"videos_v1":{"aliases":{"videos":{}}}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/_aliases":
			b, _ := io.ReadAll(r.Body)
			aliasPayload = string(b)
			_, _ = w.Write([]byte(`{"acknowledged":true}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})

	old, err := client.SwapAlias(context.Background(), "videos_v1")
	if err != nil {
		t.Fatalf("first SwapAlias failed: %v", err)
	}
	if len(old) != 0 {
		t.Fatalf("expected no old indices on first swap, got %v", old)
	}
	if strings.Contains(aliasPayload, `"remove"`) || !strings.Contains(aliasPayload, `"add":{"alias":"videos","index":"videos_v1"}`) {
		t.Fatalf("unexpected first alias payload: %s", aliasPayload)
	}

	existing = true
	old, err = client.SwapAlias(context.Background(), "videos_v2")
	if err != nil {
		t.Fatalf("second SwapAlias failed: %v", err)
	}
	if len(old) != 1 || old[0] != "videos_v1" {
		t.Fatalf("expected old=[videos_v1], got %v", old)
	}
	if !strings.Contains(aliasPayload, `"remove":{"alias":"videos","index":"videos_v1"}`) ||
		!strings.Contains(aliasPayload, `"add":{"alias":"videos","index":"videos_v2"}`) {
		t.Fatalf("unexpected swap alias payload: %s", aliasPayload)
	}
}

func TestClient_BulkUpdateCounters_Ignores404AndDisablesUpsert(t *testing.T) {
	var rawBulk string
	client, _ := newESTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/_bulk" {
			b, _ := io.ReadAll(r.Body)
			rawBulk = string(b)
			_, _ = w.Write([]byte(`{
				"errors": true,
				"items": [
					{"update": {"_id": "1", "status": 200}},
					{"update": {"_id": "2", "status": 404, "error": {"type": "document_missing_exception", "reason": "missing"}}}
				]
			}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})

	res, err := client.BulkUpdateCounters(context.Background(), []CounterPatch{
		{ID: 1, LikesCount: 10, Popularity: 20},
		{ID: 2, LikesCount: 5, Popularity: 8},
	})
	if err != nil {
		t.Fatalf("404 document_missing should not fail BulkUpdateCounters: %v", err)
	}
	if res.Updated != 1 || res.Missing != 1 || len(res.UpdatedIDs) != 1 || res.UpdatedIDs[0] != 1 {
		t.Fatalf("expected updated=1 missing=1 updatedIDs=[1], got %+v", res)
	}
	if !strings.Contains(rawBulk, `"doc_as_upsert":false`) {
		t.Fatalf("expected doc_as_upsert:false in bulk body: %s", rawBulk)
	}
}

func TestClient_Search_ParsesHitsHighlightsFacetsAndCursor(t *testing.T) {
	client, _ := newESTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/videos/_search" {
			resp := map[string]any{
				"hits": map[string]any{
					"total": map[string]any{"value": 2},
					"hits": []any{
						map[string]any{
							"_id":  "42",
							"sort": []any{9.5, 42},
							"_source": VideoDoc{
								ID:          42,
								AuthorID:    7,
								Username:    "alice",
								Title:       "Go & 并发",
								Description: "实战教程",
								Tags:        []string{"后端", "Go"},
								PlayURL:     "/static/42.mp4",
								CoverURL:    "/static/42.jpg",
								CreateTime:  1730000000000,
								LikesCount:  12,
								Popularity:  30,
							},
							"highlight": map[string]any{
								"title": []string{"<em>Go</em> &amp; <em>并发</em>"},
							},
						},
						// Extra hit (limit=1 -> size=2) triggers has_more=true.
						map[string]any{
							"_id":  "41",
							"sort": []any{5.0, 41},
							"_source": VideoDoc{
								ID:         41,
								CreateTime: 1729990000000,
							},
						},
					},
				},
				"aggregations": map[string]any{
					"top_tags": map[string]any{
						"buckets": []any{
							map[string]any{"key": "后端", "doc_count": 2},
						},
					},
				},
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})

	anchor := int64(1730000500000)
	got, err := client.Search(context.Background(), SearchVideosRequest{
		Query: "Go 并发",
		Sort:  SortRelevance,
		Limit: 1,
	}, anchor, nil)
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(got.Items) != 1 || !got.HasMore || got.Total != 2 {
		t.Fatalf("unexpected paging result: len=%d hasMore=%v total=%d", len(got.Items), got.HasMore, got.Total)
	}
	if got.Items[0].CreateTime != 1730000000 {
		t.Fatalf("expected create_time in Unix seconds (1730000000), got %d", got.Items[0].CreateTime)
	}
	if got.Items[0].Highlight == nil || len(got.Items[0].Highlight.Title) != 3 {
		t.Fatalf("unexpected highlight segments: %+v", got.Items[0].Highlight)
	}
	if len(got.Facets.Tags) != 1 || got.Facets.Tags[0].Name != "后端" {
		t.Fatalf("unexpected facets: %+v", got.Facets.Tags)
	}
	cur, err := DecodeCursor(got.NextCursor)
	if err != nil || cur.AnchorMs != anchor || cur.LastID != 42 {
		t.Fatalf("unexpected next cursor: %+v err=%v", cur, err)
	}
}
