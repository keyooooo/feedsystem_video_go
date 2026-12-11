package search

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// BuildSearchDSL constructs the raw Elasticsearch Query DSL JSON map.
// Keeping it as plain maps matches Kibana Dev Tools 1:1 for learning and debugging.
func BuildSearchDSL(req SearchVideosRequest, anchorMs int64, searchAfter []any) map[string]any {
	hasQuery := req.Query != ""

	boolQuery := map[string]any{}
	if hasQuery {
		boolQuery["must"] = []any{
			map[string]any{
				"multi_match": map[string]any{
					"query": req.Query,
					"fields": []string{
						"title^3",
						"tags.text^2.5",
						"description^1.5",
						"username^1.2",
					},
					"type": "best_fields",
				},
			},
		}
	} else {
		boolQuery["must"] = []any{map[string]any{"match_all": map[string]any{}}}
	}
	if req.AuthorID > 0 {
		boolQuery["filter"] = []any{
			map[string]any{"term": map[string]any{"author_id": req.AuthorID}},
		}
	}
	baseQuery := map[string]any{"bool": boolQuery}

	effectiveSort := EffectiveSort(req.Sort, hasQuery)
	finalQuery := baseQuery
	if effectiveSort == SortRelevance && hasQuery {
		finalQuery = map[string]any{
			"function_score": map[string]any{
				"query": baseQuery,
				"functions": []any{
					map[string]any{
						"field_value_factor": map[string]any{
							"field":    "popularity",
							"modifier": "log1p",
							"factor":   0.2,
							"missing":  0,
						},
					},
					map[string]any{
						"gauss": map[string]any{
							"create_time": map[string]any{
								"origin": anchorMs,
								"scale":  "30d",
								"decay":  0.5,
							},
						},
					},
				},
				"score_mode": "sum",
				"boost_mode": "multiply",
			},
		}
	}

	var sortClause []any
	switch effectiveSort {
	case SortHottest:
		sortClause = []any{
			map[string]any{"popularity": map[string]any{"order": "desc"}},
			map[string]any{"id": map[string]any{"order": "desc"}},
		}
	case SortLatest:
		sortClause = []any{
			map[string]any{"create_time": map[string]any{"order": "desc"}},
			map[string]any{"id": map[string]any{"order": "desc"}},
		}
	default:
		sortClause = []any{
			map[string]any{"_score": map[string]any{"order": "desc"}},
			map[string]any{"id": map[string]any{"order": "desc"}},
		}
	}

	dsl := map[string]any{
		"size":             req.Limit + 1,
		"track_total_hits": true,
		"query":            finalQuery,
		"sort":             sortClause,
		"aggs": map[string]any{
			"top_tags": map[string]any{
				"terms": map[string]any{
					"field": "tags",
					"size":  10,
				},
			},
		},
	}

	// Put tag filter in post_filter so aggs.top_tags keeps sibling topic facets visible.
	if req.Tag != "" {
		dsl["post_filter"] = map[string]any{
			"term": map[string]any{"tags": req.Tag},
		}
	}
	if hasQuery {
		dsl["highlight"] = map[string]any{
			"encoder":   "html",
			"pre_tags":  []string{"<em>"},
			"post_tags": []string{"</em>"},
			"fields": map[string]any{
				"title": map[string]any{
					"number_of_fragments": 0,
				},
				"description": map[string]any{
					"fragment_size":       160,
					"number_of_fragments": 1,
				},
			},
		}
	}
	if len(searchAfter) > 0 {
		dsl["search_after"] = searchAfter
	}
	return dsl
}

// EffectiveSort resolves relevance with an empty keyword to latest ordering.
func EffectiveSort(sortMode SortMode, hasQuery bool) SortMode {
	if sortMode == "" || sortMode == SortRelevance {
		if !hasQuery {
			return SortLatest
		}
		return SortRelevance
	}
	return sortMode
}

// Search executes the raw DSL search against the configured Elasticsearch alias.
func (c *Client) Search(ctx context.Context, req SearchVideosRequest, anchorMs int64, searchAfter []any) (*SearchVideosResponse, error) {
	if c == nil || c.es == nil {
		return nil, errors.New("elasticsearch client is not initialized")
	}
	opCtx, cancel := context.WithTimeout(ctx, c.Timeout())
	defer cancel()

	dsl := BuildSearchDSL(req, anchorMs, searchAfter)
	payload, err := json.Marshal(dsl)
	if err != nil {
		return nil, fmt.Errorf("marshal search dsl: %w", err)
	}

	res, err := c.es.Search(
		c.es.Search.WithContext(opCtx),
		c.es.Search.WithIndex(c.Alias()),
		c.es.Search.WithBody(bytes.NewReader(payload)),
	)
	if err != nil {
		return nil, fmt.Errorf("elasticsearch search: %w", err)
	}
	defer res.Body.Close()

	if res.IsError() {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return nil, fmt.Errorf("elasticsearch search status %d: %s", res.StatusCode, strings.TrimSpace(string(body)))
	}

	var raw esSearchResponse
	dec := json.NewDecoder(res.Body)
	dec.UseNumber()
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("decode elasticsearch search response: %w", err)
	}

	effectiveSort := EffectiveSort(req.Sort, req.Query != "")
	hasMore := len(raw.Hits.Hits) > req.Limit
	hits := raw.Hits.Hits
	if hasMore {
		hits = hits[:req.Limit]
	}

	items := make([]SearchVideoItem, 0, len(hits))
	for _, hit := range hits {
		doc := hit.Source
		tags := doc.Tags
		if tags == nil {
			tags = []string{}
		}
		item := SearchVideoItem{
			ID:          doc.ID,
			Author:      SearchAuthor{ID: doc.AuthorID, Username: doc.Username},
			Title:       doc.Title,
			Description: doc.Description,
			PlayURL:     doc.PlayURL,
			CoverURL:    doc.CoverURL,
			CreateTime:  doc.CreateTime / 1000,
			LikesCount:  doc.LikesCount,
			Popularity:  doc.Popularity,
			Tags:        tags,
		}
		if len(hit.Highlight) > 0 {
			hl := &VideoHighlight{}
			if titles := hit.Highlight["title"]; len(titles) > 0 {
				hl.Title = ParseESHighlight(titles[0])
			}
			if descs := hit.Highlight["description"]; len(descs) > 0 {
				hl.Description = ParseESHighlight(descs[0])
			}
			if len(hl.Title) > 0 || len(hl.Description) > 0 {
				item.Highlight = hl
			}
		}
		items = append(items, item)
	}

	var nextCursor string
	if hasMore && len(hits) > 0 {
		lastHit := hits[len(hits)-1]
		nextCursor = EncodeCursor(Cursor{
			Engine:       EngineElasticsearch,
			Sort:         effectiveSort,
			AnchorMs:     anchorMs,
			SearchAfter:  lastHit.Sort,
			CreateTimeMs: lastHit.Source.CreateTime,
			Popularity:   lastHit.Source.Popularity,
			LastID:       lastHit.Source.ID,
		})
	}

	facets := make([]TagFacet, 0, len(raw.Aggregations.TopTags.Buckets))
	for _, b := range raw.Aggregations.TopTags.Buckets {
		if b.Key == "" {
			continue
		}
		facets = append(facets, TagFacet{Name: b.Key, Count: b.DocCount})
	}

	return &SearchVideosResponse{
		Items:      items,
		Total:      raw.Hits.Total.Value,
		HasMore:    hasMore,
		NextCursor: nextCursor,
		Facets:     SearchFacets{Tags: facets},
		Engine:     EngineElasticsearch,
		Degraded:   false,
	}, nil
}

type esSearchResponse struct {
	Hits struct {
		Total struct {
			Value int64 `json:"value"`
		} `json:"total"`
		Hits []struct {
			ID        string              `json:"_id"`
			Source    VideoDoc            `json:"_source"`
			Sort      []any               `json:"sort"`
			Highlight map[string][]string `json:"highlight"`
		} `json:"hits"`
	} `json:"hits"`
	Aggregations struct {
		TopTags struct {
			Buckets []struct {
				Key      string `json:"key"`
				DocCount int64  `json:"doc_count"`
			} `json:"buckets"`
		} `json:"top_tags"`
	} `json:"aggregations"`
}
