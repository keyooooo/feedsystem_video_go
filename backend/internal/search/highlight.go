package search

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html"
	"strings"
	"unicode"
)

type SortMode string

const (
	SortRelevance SortMode = "relevance"
	SortLatest    SortMode = "latest"
	SortHottest   SortMode = "hottest"

	EngineElasticsearch = "elasticsearch"
	EngineMySQL         = "mysql"
)

type SearchVideosRequest struct {
	Query    string   `json:"query"`
	Tag      string   `json:"tag"`
	AuthorID uint     `json:"author_id"`
	Sort     SortMode `json:"sort"`
	Limit    int      `json:"limit"`
	Cursor   string   `json:"cursor"`
}

type HighlightSegment struct {
	Text    string `json:"text"`
	Matched bool   `json:"matched"`
}

type VideoHighlight struct {
	Title       []HighlightSegment `json:"title,omitempty"`
	Description []HighlightSegment `json:"description,omitempty"`
}

type SearchAuthor struct {
	ID       uint   `json:"id"`
	Username string `json:"username"`
}

type SearchVideoItem struct {
	ID          uint            `json:"id"`
	Author      SearchAuthor    `json:"author"`
	Title       string          `json:"title"`
	Description string          `json:"description,omitempty"`
	PlayURL     string          `json:"play_url"`
	CoverURL    string          `json:"cover_url"`
	CreateTime  int64           `json:"create_time"` // Unix seconds (aligned with FeedVideoItem)
	LikesCount  int64           `json:"likes_count"`
	Popularity  int64           `json:"popularity"`
	IsLiked     bool            `json:"is_liked"`
	Tags        []string        `json:"tags"`
	Highlight   *VideoHighlight `json:"highlight,omitempty"`
}

type TagFacet struct {
	Name  string `json:"name"`
	Count int64  `json:"count"`
}

type SearchFacets struct {
	Tags []TagFacet `json:"tags"`
}

type SearchVideosResponse struct {
	Items      []SearchVideoItem `json:"items"`
	Total      int64             `json:"total"`
	HasMore    bool              `json:"has_more"`
	NextCursor string            `json:"next_cursor,omitempty"`
	Facets     SearchFacets      `json:"facets"`
	Engine     string            `json:"engine"`
	Degraded   bool              `json:"degraded"`
}

// Cursor is serialized as URL-safe Base64 JSON and returned opaquely to clients.
// It carries fixed anchor_ms (preventing gauss time-decay drift across pages) plus
// cross-engine keyset values so latest/hottest can fall back mid-pagination.
type Cursor struct {
	Version      int      `json:"v"`
	Engine       string   `json:"e"`
	Sort         SortMode `json:"sort"`
	AnchorMs     int64    `json:"anchor,omitempty"`
	SearchAfter  []any    `json:"s,omitempty"`
	CreateTimeMs int64    `json:"ct,omitempty"`
	Popularity   int64    `json:"pop,omitempty"`
	LastID       uint     `json:"id,omitempty"`
	Offset       int      `json:"off,omitempty"`
}

func EncodeCursor(cur Cursor) string {
	cur.Version = 1
	b, err := json.Marshal(cur)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func DecodeCursor(raw string) (Cursor, error) {
	if strings.TrimSpace(raw) == "" {
		return Cursor{}, errors.New("empty cursor")
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return Cursor{}, errors.New("invalid cursor encoding")
	}
	var cur Cursor
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&cur); err != nil {
		return Cursor{}, errors.New("invalid cursor payload")
	}
	if cur.Version != 1 {
		return Cursor{}, errors.New("unsupported cursor version")
	}
	if cur.Engine != EngineElasticsearch && cur.Engine != EngineMySQL {
		return Cursor{}, errors.New("invalid cursor engine")
	}
	if cur.Sort != SortRelevance && cur.Sort != SortLatest && cur.Sort != SortHottest {
		return Cursor{}, errors.New("invalid cursor sort")
	}
	if cur.Offset < 0 {
		return Cursor{}, errors.New("invalid cursor offset")
	}
	if cur.Engine == EngineElasticsearch {
		if len(cur.SearchAfter) != 2 {
			return Cursor{}, errors.New("invalid elasticsearch cursor sort keys")
		}
	} else {
		if cur.Sort == SortRelevance && cur.Offset <= 0 {
			return Cursor{}, errors.New("invalid mysql relevance cursor offset")
		}
		if (cur.Sort == SortLatest || cur.Sort == SortHottest) && cur.LastID == 0 {
			return Cursor{}, errors.New("invalid mysql keyset cursor id")
		}
	}
	return cur, nil
}

// ParseESHighlight splits an ES encoder:"html" snippet on <em>...</em> tags and unescapes
// HTML entities on every segment so React can safely render plain text + <mark> without double-encoding.
func ParseESHighlight(raw string) []HighlightSegment {
	if raw == "" {
		return nil
	}
	var segments []HighlightSegment
	remaining := raw
	for len(remaining) > 0 {
		start := strings.Index(remaining, "<em>")
		if start < 0 {
			segments = appendSegment(segments, html.UnescapeString(remaining), false)
			break
		}
		if start > 0 {
			segments = appendSegment(segments, html.UnescapeString(remaining[:start]), false)
		}
		afterOpen := remaining[start+len("<em>"):]
		end := strings.Index(afterOpen, "</em>")
		if end < 0 {
			segments = appendSegment(segments, html.UnescapeString(afterOpen), true)
			break
		}
		segments = appendSegment(segments, html.UnescapeString(afterOpen[:end]), true)
		remaining = afterOpen[end+len("</em>"):]
	}
	return segments
}

// BuildFallbackHighlight produces the same HighlightSegment structure for MySQL fallback results.
func BuildFallbackHighlight(plain, query string) []HighlightSegment {
	if plain == "" || strings.TrimSpace(query) == "" {
		return nil
	}
	terms := SplitQueryTerms(query)
	if len(terms) == 0 {
		return nil
	}
	plainRunes := []rune(plain)
	lowerRunes := make([]rune, len(plainRunes))
	for i, r := range plainRunes {
		lowerRunes[i] = unicode.ToLower(r)
	}
	matched := make([]bool, len(plainRunes))
	anyMatch := false

	for _, term := range terms {
		termRunes := []rune(term)
		needle := make([]rune, len(termRunes))
		for i, r := range termRunes {
			needle[i] = unicode.ToLower(r)
		}
		if len(needle) == 0 || len(needle) > len(lowerRunes) {
			continue
		}
		for i := 0; i <= len(lowerRunes)-len(needle); i++ {
			eq := true
			for j := range needle {
				if lowerRunes[i+j] != needle[j] {
					eq = false
					break
				}
			}
			if eq {
				anyMatch = true
				for j := range needle {
					matched[i+j] = true
				}
			}
		}
	}
	if !anyMatch {
		return nil
	}

	var segments []HighlightSegment
	start := 0
	for start < len(plainRunes) {
		flag := matched[start]
		end := start + 1
		for end < len(plainRunes) && matched[end] == flag {
			end++
		}
		segments = append(segments, HighlightSegment{
			Text:    string(plainRunes[start:end]),
			Matched: flag,
		})
		start = end
	}
	return segments
}

// SplitQueryTerms extracts unique non-empty whitespace-delimited terms from a query string.
func SplitQueryTerms(query string) []string {
	fields := strings.FieldsFunc(strings.TrimSpace(query), unicode.IsSpace)
	seen := make(map[string]bool, len(fields))
	terms := make([]string, 0, len(fields))
	for _, f := range fields {
		low := strings.ToLower(f)
		if !seen[low] {
			seen[low] = true
			terms = append(terms, f)
		}
	}
	return terms
}

func appendSegment(segments []HighlightSegment, text string, matched bool) []HighlightSegment {
	if text == "" {
		return segments
	}
	if len(segments) > 0 && segments[len(segments)-1].Matched == matched {
		segments[len(segments)-1].Text += text
		return segments
	}
	return append(segments, HighlightSegment{Text: text, Matched: matched})
}
