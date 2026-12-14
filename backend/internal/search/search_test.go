package search

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"feedsystem_video_go/internal/video"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type dryRunConnector struct{}

func (dryRunConnector) Connect(context.Context) (driver.Conn, error) {
	return nil, errors.New("dry-run connector must not dial")
}
func (dryRunConnector) Driver() driver.Driver { return nil }

func newDryRunRepo(t *testing.T) *Repository {
	t.Helper()
	sqlDB := sql.OpenDB(dryRunConnector{})
	t.Cleanup(func() { _ = sqlDB.Close() })

	db, err := gorm.Open(mysql.New(mysql.Config{
		Conn:                      sqlDB,
		SkipInitializeWithVersion: true,
	}), &gorm.Config{
		DryRun:               true,
		DisableAutomaticPing: true,
	})
	if err != nil {
		t.Fatalf("open dry-run gorm db: %v", err)
	}
	return NewRepository(db)
}

func TestCanUseFullText(t *testing.T) {
	if !CanUseFullText("高并发 短视频") {
		t.Fatalf("expected >=2 rune Chinese terms to use FULLTEXT")
	}
	if !CanUseFullText("Go React") {
		t.Fatalf("expected >=2 char English terms to use FULLTEXT")
	}
	if CanUseFullText("光") {
		t.Fatalf("expected 1-char Chinese term to fall back to LIKE")
	}
	if CanUseFullText("C 语言") {
		t.Fatalf("expected query with 1-char term to fall back to LIKE")
	}
	if CanUseFullText("   ") {
		t.Fatalf("expected empty query not to use FULLTEXT")
	}
}

func TestCursorRoundTripAndValidation(t *testing.T) {
	rel := Cursor{Mode: ModeFullText, Sort: SortRelevance, Offset: 12}
	got, err := DecodeCursor(EncodeCursor(rel))
	if err != nil || got.Mode != ModeFullText || got.Sort != SortRelevance || got.Offset != 12 {
		t.Fatalf("unexpected relevance cursor: %+v err=%v", got, err)
	}

	lat := Cursor{Mode: ModeLike, Sort: SortLatest, CreateTimeMs: 1730000000000, LastID: 42}
	got, err = DecodeCursor(EncodeCursor(lat))
	if err != nil || got.Mode != ModeLike || got.LastID != 42 {
		t.Fatalf("unexpected latest cursor: %+v err=%v", got, err)
	}

	for _, bad := range []string{
		"",
		"!!!invalid!!!",
		EncodeCursor(Cursor{Mode: ModeFullText, Sort: SortRelevance, Offset: 0}),
		EncodeCursor(Cursor{Mode: ModeFullText, Sort: SortRelevance, Offset: 10001}),
		EncodeCursor(Cursor{Mode: ModeFullText, Sort: SortLatest, LastID: 0}),
		EncodeCursor(Cursor{Mode: "bogus", Sort: SortLatest, LastID: 1}),
	} {
		if _, err := DecodeCursor(bad); err == nil {
			t.Errorf("expected error for invalid cursor %q", bad)
		}
	}
}

func TestBuildHighlight_UnicodeAndEscaping(t *testing.T) {
	got := BuildHighlight("Go 语言并发教程 & channel", "go 并发")
	want := []HighlightSegment{
		{Text: "Go", Matched: true},
		{Text: " 语言", Matched: false},
		{Text: "并发", Matched: true},
		{Text: "教程 & channel", Matched: false},
	}
	if len(got) != len(want) {
		t.Fatalf("segment count mismatch: got %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("segment %d mismatch: got %+v, want %+v", i, got[i], want[i])
		}
	}

	// Turkish dotted capital 'İ' expands under strings.ToLower and must not panic.
	unicodeSegs := BuildHighlight("İstanbul İİİ Go", "go")
	if len(unicodeSegs) != 2 || !unicodeSegs[1].Matched || unicodeSegs[1].Text != "Go" {
		t.Fatalf("unexpected unicode highlight segments: %+v", unicodeSegs)
	}
}

func TestEscapeLikePattern(t *testing.T) {
	if got := EscapeLikePattern(`100%_a!b`); got != `100!%!_a!!b` {
		t.Fatalf("unexpected escaped pattern: %q", got)
	}
}

func TestRepository_BuildBaseQuery_FullTextAndLikeCap(t *testing.T) {
	repo := newDryRunRepo(t)

	ftSQL := repo.buildBaseQuery(context.Background(), SearchVideosRequest{
		Query:    "Go 高并发",
		AuthorID: 5,
	}, true).Find(&[]video.Video{}).Statement.SQL.String()
	for _, want := range []string{
		"videos.author_id = ?",
		"MATCH(videos.title, videos.description, videos.username) AGAINST(? IN BOOLEAN MODE)",
		"EXISTS (SELECT 1 FROM video_tags",
	} {
		if !strings.Contains(ftSQL, want) {
			t.Errorf("expected FULLTEXT SQL to contain %q, got: %s", want, ftSQL)
		}
	}
	if got, ok := BuildBooleanFullTextQuery(`+Go "高并发！" @test`); !ok || got != `+"Go" +"高并发" +"test"` {
		t.Errorf("unexpected sanitized boolean query: got=%q ok=%v", got, ok)
	}
	for _, unsafe := range []string{"...", "###", "!!!", `foo\`, "ab\x00cd"} {
		if got, ok := BuildBooleanFullTextQuery(unsafe); ok {
			t.Errorf("expected unsafe/punctuation query %q to fall back to LIKE, got %q", unsafe, got)
		}
	}

	// Verify GORM emits ORDER BY (MATCH(...)) via clause.OrderBy{Expression: ...}.
	ftQuery, _ := BuildBooleanFullTextQuery("Go 高并发")
	orderedSQL := repo.buildBaseQuery(context.Background(), SearchVideosRequest{
		Query: "Go 高并发",
	}, true).Clauses(clause.OrderBy{
		Expression: gorm.Expr(
			"(MATCH(videos.title, videos.description, videos.username) AGAINST(? IN BOOLEAN MODE) * 10 + LN(1 + GREATEST(videos.popularity, 0))) DESC, videos.create_time DESC, videos.id DESC",
			ftQuery,
		),
	}).Find(&[]video.Video{}).Statement.SQL.String()
	if !strings.Contains(orderedSQL, "ORDER BY (MATCH(videos.title, videos.description, videos.username) AGAINST(? IN BOOLEAN MODE)") {
		t.Errorf("expected ORDER BY (MATCH(...)) in SQL, got: %s", orderedSQL)
	}

	likeSQL := repo.buildBaseQuery(context.Background(), SearchVideosRequest{
		Query: "t1 t2 t3 t4 t5 t6 t7 t8 t9 t10",
	}, false).Find(&[]video.Video{}).Statement.SQL.String()
	if !strings.Contains(likeSQL, "ESCAPE '!'") {
		t.Errorf("expected ESCAPE '!' in LIKE SQL: %s", likeSQL)
	}
	if got := strings.Count(likeSQL, "EXISTS (SELECT 1 FROM video_tags"); got != maxQueryTerms {
		t.Errorf("expected %d capped EXISTS clauses, got %d", maxQueryTerms, got)
	}
}

type fakeStore struct {
	fn func(ctx context.Context, req SearchVideosRequest, cur *Cursor) (*SearchVideosResponse, error)
}

func (f *fakeStore) Search(ctx context.Context, req SearchVideosRequest, cur *Cursor) (*SearchVideosResponse, error) {
	return f.fn(ctx, req, cur)
}

type fakeLikes struct {
	liked map[uint]bool
}

func (f *fakeLikes) BatchGetLiked(_ context.Context, _ []uint, _ uint) (map[uint]bool, error) {
	return f.liked, nil
}

func TestServiceAndHandler_ValidationAndLikeHydration(t *testing.T) {
	gin.SetMode(gin.TestMode)

	svc := NewService(&fakeStore{
		fn: func(_ context.Context, _ SearchVideosRequest, _ *Cursor) (*SearchVideosResponse, error) {
			return &SearchVideosResponse{
				Items:  []SearchVideoItem{{ID: 10, Title: "Go 并发"}},
				Total:  1,
				Facets: SearchFacets{Tags: []TagFacet{{Name: "Go", Count: 1}}},
			}, nil
		},
	}, &fakeLikes{liked: map[uint]bool{10: true}})

	resp, err := svc.SearchVideos(context.Background(), SearchVideosRequest{Query: "Go"}, 7)
	if err != nil {
		t.Fatalf("SearchVideos failed: %v", err)
	}
	if !resp.Items[0].IsLiked {
		t.Fatalf("expected is_liked=true after hydration")
	}

	h := NewHandler(svc)
	r := gin.New()
	r.POST("/search/videos", h.SearchVideos)

	// 400 on query > 100 runes
	longBody, _ := json.Marshal(SearchVideosRequest{Query: strings.Repeat("中", 101)})
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/search/videos", bytes.NewReader(longBody))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on oversized query, got %d", w.Code)
	}

	// 400 on invalid sort
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/search/videos", strings.NewReader(`{"sort":"invalid"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid sort, got %d", w.Code)
	}

	// 400 on mismatched cursor sort
	badCur := EncodeCursor(Cursor{Mode: ModeFullText, Sort: SortHottest, LastID: 1})
	curBody, _ := json.Marshal(SearchVideosRequest{Query: "Go", Sort: SortLatest, Cursor: badCur})
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/search/videos", bytes.NewReader(curBody))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on mismatched cursor sort, got %d", w.Code)
	}
}
