package search

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// BulkCounterResult summarizes per-document outcomes from BulkUpdateCounters so callers
// only mark actually updated documents as synced (never 404/missing documents).
type BulkCounterResult struct {
	Updated    int
	Missing    int
	UpdatedIDs []uint
}

// UpsertVideo idempotently indexes or replaces a video document by its numeric ID.
func (c *Client) UpsertVideo(ctx context.Context, doc VideoDoc) error {
	if c == nil || c.es == nil {
		return errors.New("elasticsearch client is not initialized")
	}
	opCtx, cancel := c.withWriteTimeout(ctx)
	defer cancel()

	if doc.Tags == nil {
		doc.Tags = []string{}
	}
	payload, err := json.Marshal(doc)
	if err != nil {
		return fmt.Errorf("marshal video doc %d: %w", doc.ID, err)
	}
	res, err := c.es.Index(
		c.Alias(),
		bytes.NewReader(payload),
		c.es.Index.WithContext(opCtx),
		c.es.Index.WithDocumentID(strconv.FormatUint(uint64(doc.ID), 10)),
	)
	if err != nil {
		return fmt.Errorf("index video %d: %w", doc.ID, err)
	}
	defer res.Body.Close()
	if res.IsError() {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 2048))
		return fmt.Errorf("index video %d status %d: %s", doc.ID, res.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

// DeleteVideo removes a video document by ID, treating 404 as idempotent success.
func (c *Client) DeleteVideo(ctx context.Context, videoID uint) error {
	if c == nil || c.es == nil {
		return errors.New("elasticsearch client is not initialized")
	}
	opCtx, cancel := c.withWriteTimeout(ctx)
	defer cancel()

	res, err := c.es.Delete(
		c.Alias(),
		strconv.FormatUint(uint64(videoID), 10),
		c.es.Delete.WithContext(opCtx),
	)
	if err != nil {
		return fmt.Errorf("delete video %d: %w", videoID, err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return nil
	}
	if res.IsError() {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 2048))
		return fmt.Errorf("delete video %d status %d: %s", videoID, res.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

// BulkIndex writes a batch of video documents using the ES _bulk NDJSON API.
func (c *Client) BulkIndex(ctx context.Context, targetIndex string, docs []VideoDoc) error {
	if c == nil || c.es == nil {
		return errors.New("elasticsearch client is not initialized")
	}
	if len(docs) == 0 {
		return nil
	}
	opCtx, cancel := c.withWriteTimeout(ctx)
	defer cancel()

	if targetIndex == "" {
		targetIndex = c.Alias()
	}
	var buf bytes.Buffer
	for _, doc := range docs {
		if doc.Tags == nil {
			doc.Tags = []string{}
		}
		meta := map[string]any{
			"index": map[string]any{
				"_index": targetIndex,
				"_id":    strconv.FormatUint(uint64(doc.ID), 10),
			},
		}
		metaBytes, err := json.Marshal(meta)
		if err != nil {
			return err
		}
		docBytes, err := json.Marshal(doc)
		if err != nil {
			return err
		}
		buf.Write(metaBytes)
		buf.WriteByte('\n')
		buf.Write(docBytes)
		buf.WriteByte('\n')
	}

	res, err := c.es.Bulk(bytes.NewReader(buf.Bytes()), c.es.Bulk.WithContext(opCtx))
	if err != nil {
		return fmt.Errorf("bulk index: %w", err)
	}
	defer res.Body.Close()
	if res.IsError() {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return fmt.Errorf("bulk index status %d: %s", res.StatusCode, strings.TrimSpace(string(body)))
	}
	var parsed bulkResponse
	if err := json.NewDecoder(res.Body).Decode(&parsed); err != nil {
		return fmt.Errorf("decode bulk index response: %w", err)
	}
	if parsed.Errors {
		for _, item := range parsed.Items {
			if item.Index != nil && item.Index.Error != nil {
				return fmt.Errorf("bulk index item %s failed (%d): %s", item.Index.ID, item.Index.Status, item.Index.Error.Reason)
			}
		}
		return errors.New("bulk index reported item errors")
	}
	return nil
}

// BulkUpdateCounters applies partial updates to likes_count and popularity with doc_as_upsert=false.
// Item-level 404 (document not yet indexed) is counted as missing and omitted from UpdatedIDs so
// callers retry it on a future tick once the document lands.
func (c *Client) BulkUpdateCounters(ctx context.Context, patches []CounterPatch) (BulkCounterResult, error) {
	if c == nil || c.es == nil {
		return BulkCounterResult{}, errors.New("elasticsearch client is not initialized")
	}
	if len(patches) == 0 {
		return BulkCounterResult{}, nil
	}
	opCtx, cancel := c.withWriteTimeout(ctx)
	defer cancel()

	var buf bytes.Buffer
	for _, p := range patches {
		meta := map[string]any{
			"update": map[string]any{
				"_index": c.Alias(),
				"_id":    strconv.FormatUint(uint64(p.ID), 10),
			},
		}
		body := map[string]any{
			"doc": map[string]any{
				"likes_count": p.LikesCount,
				"popularity":  p.Popularity,
			},
			"doc_as_upsert": false,
		}
		metaBytes, err := json.Marshal(meta)
		if err != nil {
			return BulkCounterResult{}, err
		}
		bodyBytes, err := json.Marshal(body)
		if err != nil {
			return BulkCounterResult{}, err
		}
		buf.Write(metaBytes)
		buf.WriteByte('\n')
		buf.Write(bodyBytes)
		buf.WriteByte('\n')
	}

	res, err := c.es.Bulk(bytes.NewReader(buf.Bytes()), c.es.Bulk.WithContext(opCtx))
	if err != nil {
		return BulkCounterResult{}, fmt.Errorf("bulk update counters: %w", err)
	}
	defer res.Body.Close()
	if res.IsError() {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return BulkCounterResult{}, fmt.Errorf("bulk update counters status %d: %s", res.StatusCode, strings.TrimSpace(string(body)))
	}
	var parsed bulkResponse
	if err := json.NewDecoder(res.Body).Decode(&parsed); err != nil {
		return BulkCounterResult{}, fmt.Errorf("decode bulk update response: %w", err)
	}
	result := BulkCounterResult{
		UpdatedIDs: make([]uint, 0, len(parsed.Items)),
	}
	var firstErr error
	for _, item := range parsed.Items {
		if item.Update == nil {
			continue
		}
		if item.Update.Status == http.StatusNotFound {
			result.Missing++
			continue
		}
		if item.Update.Error != nil || item.Update.Status >= 400 {
			if firstErr == nil {
				reason := ""
				if item.Update.Error != nil {
					reason = item.Update.Error.Reason
				}
				firstErr = fmt.Errorf("bulk update item %s failed (%d): %s", item.Update.ID, item.Update.Status, reason)
			}
			continue
		}
		result.Updated++
		if parsedID, parseErr := strconv.ParseUint(item.Update.ID, 10, 64); parseErr == nil && parsedID > 0 {
			result.UpdatedIDs = append(result.UpdatedIDs, uint(parsedID))
		}
	}
	return result, firstErr
}

type bulkResponse struct {
	Errors bool       `json:"errors"`
	Items  []bulkItem `json:"items"`
}

type bulkItem struct {
	Index  *bulkItemResult `json:"index,omitempty"`
	Update *bulkItemResult `json:"update,omitempty"`
}

type bulkItemResult struct {
	ID     string         `json:"_id"`
	Status int            `json:"status"`
	Error  *bulkItemError `json:"error,omitempty"`
}

type bulkItemError struct {
	Type   string `json:"type"`
	Reason string `json:"reason"`
}
