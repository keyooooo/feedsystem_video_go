package search

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
)

// VideoDoc represents a single searchable video document stored in Elasticsearch.
type VideoDoc struct {
	ID          uint     `json:"id"`
	AuthorID    uint     `json:"author_id"`
	Username    string   `json:"username"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	PlayURL     string   `json:"play_url"`
	CoverURL    string   `json:"cover_url"`
	CreateTime  int64    `json:"create_time"` // epoch_millis
	LikesCount  int64    `json:"likes_count"`
	Popularity  int64    `json:"popularity"`
}

// CounterPatch carries mutable engagement counters synced in batches to ES.
type CounterPatch struct {
	ID         uint
	LikesCount int64
	Popularity int64
}

// VideoIndexMapping builds the ES 8.x index definition with IK Chinese analyzers.
// When alias is non-empty, it is attached atomically on index creation.
func VideoIndexMapping(alias string) map[string]any {
	body := map[string]any{
		"settings": map[string]any{
			"number_of_shards":   1,
			"number_of_replicas": 0,
			"refresh_interval":   "1s",
		},
		"mappings": map[string]any{
			"properties": map[string]any{
				"id":        map[string]any{"type": "long"},
				"author_id": map[string]any{"type": "long"},
				"username": map[string]any{
					"type":            "text",
					"analyzer":        "ik_max_word",
					"search_analyzer": "ik_smart",
					"fields": map[string]any{
						"keyword": map[string]any{"type": "keyword"},
					},
				},
				"title": map[string]any{
					"type":            "text",
					"analyzer":        "ik_max_word",
					"search_analyzer": "ik_smart",
				},
				"description": map[string]any{
					"type":            "text",
					"analyzer":        "ik_max_word",
					"search_analyzer": "ik_smart",
				},
				"tags": map[string]any{
					"type": "keyword",
					"fields": map[string]any{
						"text": map[string]any{
							"type":            "text",
							"analyzer":        "ik_smart",
							"search_analyzer": "ik_smart",
						},
					},
				},
				"play_url":    map[string]any{"type": "keyword", "index": false},
				"cover_url":   map[string]any{"type": "keyword", "index": false},
				"create_time": map[string]any{"type": "date", "format": "epoch_millis"},
				"likes_count": map[string]any{"type": "long"},
				"popularity":  map[string]any{"type": "long"},
			},
		},
	}
	if strings.TrimSpace(alias) != "" {
		body["aliases"] = map[string]any{alias: map[string]any{}}
	}
	return body
}

// EnsureIndex idempotently ensures the search alias exists.
// It checks HEAD /_alias/{alias} first; if absent, it creates {alias}_v1 with the alias
// embedded atomically in the PUT body and tolerates concurrent creation races.
func (c *Client) EnsureIndex(ctx context.Context) error {
	if c == nil || c.es == nil {
		return errors.New("elasticsearch client is not initialized")
	}
	opCtx, cancel := c.withWriteTimeout(ctx)
	defer cancel()

	exists, err := c.aliasExists(opCtx, c.Alias())
	if err != nil {
		return err
	}
	if exists {
		return nil
	}

	initialIndex := c.Alias() + "_v1"
	payload, err := json.Marshal(VideoIndexMapping(c.Alias()))
	if err != nil {
		return fmt.Errorf("marshal index mapping: %w", err)
	}

	res, err := c.es.Indices.Create(
		initialIndex,
		c.es.Indices.Create.WithContext(opCtx),
		c.es.Indices.Create.WithBody(bytes.NewReader(payload)),
	)
	if err != nil {
		return fmt.Errorf("create index %s: %w", initialIndex, err)
	}
	defer res.Body.Close()

	if !res.IsError() {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	if res.StatusCode == http.StatusBadRequest && strings.Contains(string(body), "resource_already_exists_exception") {
		exists, checkErr := c.aliasExists(opCtx, c.Alias())
		if checkErr != nil {
			return checkErr
		}
		if exists {
			return nil
		}
		_, swapErr := c.SwapAlias(opCtx, initialIndex)
		return swapErr
	}
	return fmt.Errorf("create index %s status %d: %s", initialIndex, res.StatusCode, strings.TrimSpace(string(body)))
}

func (c *Client) aliasExists(ctx context.Context, alias string) (bool, error) {
	res, err := c.es.Indices.ExistsAlias(
		[]string{alias},
		c.es.Indices.ExistsAlias.WithContext(ctx),
	)
	if err != nil {
		return false, fmt.Errorf("check alias %s: %w", alias, err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusOK {
		return true, nil
	}
	if res.StatusCode == http.StatusNotFound {
		return false, nil
	}
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
	return false, fmt.Errorf("check alias %s status %d: %s", alias, res.StatusCode, strings.TrimSpace(string(body)))
}

// CreateVersionedIndex creates a new backing index without attaching the alias yet (for zero-downtime reindex).
func (c *Client) CreateVersionedIndex(ctx context.Context, indexName string) error {
	if c == nil || c.es == nil {
		return errors.New("elasticsearch client is not initialized")
	}
	opCtx, cancel := c.withWriteTimeout(ctx)
	defer cancel()

	payload, err := json.Marshal(VideoIndexMapping(""))
	if err != nil {
		return fmt.Errorf("marshal index mapping: %w", err)
	}
	res, err := c.es.Indices.Create(
		indexName,
		c.es.Indices.Create.WithContext(opCtx),
		c.es.Indices.Create.WithBody(bytes.NewReader(payload)),
	)
	if err != nil {
		return fmt.Errorf("create versioned index %s: %w", indexName, err)
	}
	defer res.Body.Close()
	if res.IsError() {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return fmt.Errorf("create versioned index %s status %d: %s", indexName, res.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

// SwapAlias atomically points c.Alias() to newIndex and returns previously bound index names.
func (c *Client) SwapAlias(ctx context.Context, newIndex string) ([]string, error) {
	if c == nil || c.es == nil {
		return nil, errors.New("elasticsearch client is not initialized")
	}
	opCtx, cancel := c.withWriteTimeout(ctx)
	defer cancel()

	alias := c.Alias()
	oldIndices, err := c.getAliasIndices(opCtx, alias)
	if err != nil {
		return nil, err
	}

	actions := make([]map[string]any, 0, len(oldIndices)+1)
	for _, old := range oldIndices {
		if old == newIndex {
			continue
		}
		actions = append(actions, map[string]any{
			"remove": map[string]any{"index": old, "alias": alias},
		})
	}
	actions = append(actions, map[string]any{
		"add": map[string]any{"index": newIndex, "alias": alias},
	})

	payload, err := json.Marshal(map[string]any{"actions": actions})
	if err != nil {
		return nil, fmt.Errorf("marshal alias swap: %w", err)
	}
	res, err := c.es.Indices.UpdateAliases(
		bytes.NewReader(payload),
		c.es.Indices.UpdateAliases.WithContext(opCtx),
	)
	if err != nil {
		return nil, fmt.Errorf("swap alias %s to %s: %w", alias, newIndex, err)
	}
	defer res.Body.Close()
	if res.IsError() {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return nil, fmt.Errorf("swap alias %s status %d: %s", alias, res.StatusCode, strings.TrimSpace(string(body)))
	}
	return oldIndices, nil
}

func (c *Client) getAliasIndices(ctx context.Context, alias string) ([]string, error) {
	res, err := c.es.Indices.GetAlias(
		c.es.Indices.GetAlias.WithContext(ctx),
		c.es.Indices.GetAlias.WithName(alias),
	)
	if err != nil {
		return nil, fmt.Errorf("get alias %s: %w", alias, err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if res.IsError() {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 2048))
		return nil, fmt.Errorf("get alias %s status %d: %s", alias, res.StatusCode, strings.TrimSpace(string(body)))
	}
	var parsed map[string]any
	if err := json.NewDecoder(res.Body).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("decode alias %s response: %w", alias, err)
	}
	indices := make([]string, 0, len(parsed))
	for idx := range parsed {
		indices = append(indices, idx)
	}
	sort.Strings(indices)
	return indices, nil
}

// Refresh forces an explicit refresh on indexName (used by reindex CLI before counting docs).
func (c *Client) Refresh(ctx context.Context, indexName string) error {
	if c == nil || c.es == nil {
		return errors.New("elasticsearch client is not initialized")
	}
	opCtx, cancel := c.withWriteTimeout(ctx)
	defer cancel()

	res, err := c.es.Indices.Refresh(
		c.es.Indices.Refresh.WithContext(opCtx),
		c.es.Indices.Refresh.WithIndex(indexName),
	)
	if err != nil {
		return fmt.Errorf("refresh index %s: %w", indexName, err)
	}
	defer res.Body.Close()
	if res.IsError() {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
		return fmt.Errorf("refresh index %s status %d: %s", indexName, res.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

// CountDocs returns the document count of an index.
func (c *Client) CountDocs(ctx context.Context, indexName string) (int64, error) {
	if c == nil || c.es == nil {
		return 0, errors.New("elasticsearch client is not initialized")
	}
	opCtx, cancel := c.withWriteTimeout(ctx)
	defer cancel()

	res, err := c.es.Count(
		c.es.Count.WithContext(opCtx),
		c.es.Count.WithIndex(indexName),
	)
	if err != nil {
		return 0, fmt.Errorf("count docs in %s: %w", indexName, err)
	}
	defer res.Body.Close()
	if res.IsError() {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
		return 0, fmt.Errorf("count docs in %s status %d: %s", indexName, res.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		Count int64 `json:"count"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return 0, fmt.Errorf("decode count response: %w", err)
	}
	return out.Count, nil
}

// DeleteIndex removes an old backing index (used by reindex CLI with -prune).
func (c *Client) DeleteIndex(ctx context.Context, indexName string) error {
	if c == nil || c.es == nil {
		return errors.New("elasticsearch client is not initialized")
	}
	opCtx, cancel := c.withWriteTimeout(ctx)
	defer cancel()

	res, err := c.es.Indices.Delete(
		[]string{indexName},
		c.es.Indices.Delete.WithContext(opCtx),
	)
	if err != nil {
		return fmt.Errorf("delete index %s: %w", indexName, err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return nil
	}
	if res.IsError() {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
		return fmt.Errorf("delete index %s status %d: %s", indexName, res.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}
