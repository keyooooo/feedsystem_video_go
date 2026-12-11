package search

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBuildSearchDSL_RelevanceWithTagAndCursor(t *testing.T) {
	anchor := int64(1730000000000)
	dsl := BuildSearchDSL(SearchVideosRequest{
		Query:    "Go 并发",
		Tag:      "后端",
		AuthorID: 9,
		Sort:     SortRelevance,
		Limit:    12,
	}, anchor, []any{4.5, 42})

	raw, err := json.Marshal(dsl)
	if err != nil {
		t.Fatalf("marshal dsl: %v", err)
	}
	s := string(raw)

	for _, want := range []string{
		`"size":13`,
		`"function_score"`,
		`"origin":1730000000000`,
		`"title^3"`,
		`"tags.text^2.5"`,
		`"post_filter":{"term":{"tags":"后端"}}`,
		`"top_tags"`,
		`"encoder":"html"`,
		`"search_after":[4.5,42]`,
		`"author_id":9`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("expected DSL to contain %s, got: %s", want, s)
		}
	}
}

func TestBuildSearchDSL_EmptyQueryRelevanceFallsBackToLatest(t *testing.T) {
	dsl := BuildSearchDSL(SearchVideosRequest{
		Query: "",
		Sort:  SortRelevance,
		Limit: 10,
	}, 1730000000000, nil)

	raw, err := json.Marshal(dsl)
	if err != nil {
		t.Fatalf("marshal dsl: %v", err)
	}
	s := string(raw)
	if strings.Contains(s, `"function_score"`) {
		t.Fatalf("empty query should not use function_score: %s", s)
	}
	if strings.Contains(s, `"highlight"`) {
		t.Fatalf("empty query should not request highlight: %s", s)
	}
	if !strings.Contains(s, `"create_time":{"order":"desc"}`) {
		t.Fatalf("empty query relevance should sort by create_time desc: %s", s)
	}
}

func TestCursorRoundTripAndValidation(t *testing.T) {
	orig := Cursor{
		Engine:       EngineElasticsearch,
		Sort:         SortRelevance,
		AnchorMs:     1730000000123,
		SearchAfter:  []any{12.5, float64(42)},
		CreateTimeMs: 1730000000000,
		Popularity:   88,
		LastID:       42,
	}
	encoded := EncodeCursor(orig)
	got, err := DecodeCursor(encoded)
	if err != nil {
		t.Fatalf("decode cursor: %v", err)
	}
	if got.Engine != orig.Engine || got.Sort != orig.Sort || got.AnchorMs != orig.AnchorMs || got.LastID != orig.LastID {
		t.Fatalf("unexpected decoded cursor: %+v", got)
	}

	if _, err := DecodeCursor("!!!not-base64!!!"); err == nil {
		t.Fatalf("expected error on invalid base64 cursor")
	}
	if _, err := DecodeCursor(""); err == nil {
		t.Fatalf("expected error on empty cursor")
	}
	// ES cursor with wrong SearchAfter arity must be rejected as 400 validation error.
	badArity := EncodeCursor(Cursor{Engine: EngineElasticsearch, Sort: SortRelevance, SearchAfter: []any{1, 2, 3}})
	if _, err := DecodeCursor(badArity); err == nil {
		t.Fatalf("expected error on ES cursor with 3 sort keys")
	}
	// MySQL keyset cursor with LastID=0 must be rejected.
	badKeyset := EncodeCursor(Cursor{Engine: EngineMySQL, Sort: SortLatest, LastID: 0})
	if _, err := DecodeCursor(badKeyset); err == nil {
		t.Fatalf("expected error on mysql latest cursor with LastID=0")
	}
}

func TestParseESHighlight_UnescapesEntitiesWithoutXSS(t *testing.T) {
	// ES encoder:"html" encodes user HTML & punctuation before wrapping matches in <em>...</em>.
	raw := `Go&#x2F;React &amp; <em>泛型</em> &lt;img src=x onerror=alert(1)&gt;`
	got := ParseESHighlight(raw)

	want := []HighlightSegment{
		{Text: "Go/React & ", Matched: false},
		{Text: "泛型", Matched: true},
		{Text: " <img src=x onerror=alert(1)>", Matched: false},
	}
	if len(got) != len(want) {
		t.Fatalf("segment count mismatch: got %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("segment %d mismatch: got %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestBuildFallbackHighlight(t *testing.T) {
	got := BuildFallbackHighlight("Go 语言并发教程 & channel", "go 并发")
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

	// Regression test: Turkish dotted capital 'İ' (U+0130) expands under strings.ToLower
	// and must not panic with index out of range.
	unicodeSegs := BuildFallbackHighlight("İstanbul İİİ Go", "go")
	if len(unicodeSegs) != 2 || !unicodeSegs[1].Matched || unicodeSegs[1].Text != "Go" {
		t.Fatalf("unexpected unicode highlight segments: %+v", unicodeSegs)
	}
}

func TestEscapeLikePattern(t *testing.T) {
	if got := EscapeLikePattern(`100%_a!b`); got != `100!%!_a!!b` {
		t.Fatalf("unexpected escaped pattern: %q", got)
	}
}
