package search

import (
	"context"
	"errors"
	"feedsystem_video_go/internal/apierror"
	"fmt"
	"log"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	defaultSearchLimit = 12
	maxSearchLimit     = 50
	maxQueryRunes      = 100
	maxTagRunes        = 100
)

var (
	// ErrCursorConflict indicates an ES relevance cursor cannot be continued after falling back to MySQL.
	ErrCursorConflict = errors.New("search cursor expired due to engine fallback; please restart from page 1")
)

// SearchEngine abstracts Elasticsearch query execution for unit testing and fallback orchestration.
type SearchEngine interface {
	Search(ctx context.Context, req SearchVideosRequest, anchorMs int64, searchAfter []any) (*SearchVideosResponse, error)
}

// FallbackRepository abstracts MySQL search fallback and live count hydration.
type FallbackRepository interface {
	SearchFallback(ctx context.Context, req SearchVideosRequest, cur *Cursor) (*SearchVideosResponse, error)
	BatchGetLiveCounts(ctx context.Context, videoIDs []uint) (map[uint]CounterPatch, error)
}

// LikeLookup abstracts per-viewer liked status hydration.
type LikeLookup interface {
	BatchGetLiked(ctx context.Context, videoIDs []uint, accountID uint) (map[uint]bool, error)
}

type Service struct {
	engine   SearchEngine
	repo     FallbackRepository
	likeRepo LikeLookup
	now      func() time.Time
}

func NewService(engine SearchEngine, repo FallbackRepository, likeRepo LikeLookup) *Service {
	return &Service{
		engine:   engine,
		repo:     repo,
		likeRepo: likeRepo,
		now:      time.Now,
	}
}

// SearchVideos validates the query, runs Elasticsearch with automatic MySQL fallback,
// and hydrates live counts and per-viewer is_liked state.
func (s *Service) SearchVideos(ctx context.Context, req SearchVideosRequest, viewerID uint) (*SearchVideosResponse, error) {
	if s == nil || s.repo == nil {
		return nil, errors.New("search service is not initialized")
	}

	req.Query = strings.TrimSpace(req.Query)
	req.Tag = strings.TrimSpace(req.Tag)
	req.Cursor = strings.TrimSpace(req.Cursor)

	if utf8.RuneCountInString(req.Query) > maxQueryRunes {
		return nil, fmt.Errorf("%w: query must be at most %d characters", apierror.ErrValidation, maxQueryRunes)
	}
	if utf8.RuneCountInString(req.Tag) > maxTagRunes {
		return nil, fmt.Errorf("%w: tag must be at most %d characters", apierror.ErrValidation, maxTagRunes)
	}
	if req.Sort == "" {
		req.Sort = SortRelevance
	}
	switch req.Sort {
	case SortRelevance, SortLatest, SortHottest:
	default:
		return nil, fmt.Errorf("%w: unsupported sort mode %q", apierror.ErrValidation, req.Sort)
	}
	if req.Limit <= 0 {
		req.Limit = defaultSearchLimit
	} else if req.Limit > maxSearchLimit {
		req.Limit = maxSearchLimit
	}

	effectiveSort := EffectiveSort(req.Sort, req.Query != "")
	var cur *Cursor
	if req.Cursor != "" {
		decoded, err := DecodeCursor(req.Cursor)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", apierror.ErrValidation, err)
		}
		if decoded.Sort != effectiveSort {
			return nil, fmt.Errorf("%w: cursor sort %q does not match requested sort %q", apierror.ErrValidation, decoded.Sort, effectiveSort)
		}
		cur = &decoded
	}

	var resp *SearchVideosResponse
	var err error

	useES := s.engine != nil && !(cur != nil && cur.Engine == EngineMySQL && effectiveSort == SortRelevance)
	if useES {
		anchorMs := s.now().UnixMilli()
		var searchAfter []any
		if cur != nil {
			if cur.AnchorMs > 0 {
				anchorMs = cur.AnchorMs
			}
			searchAfter = esSearchAfterFromCursor(*cur, effectiveSort)
		}
		resp, err = s.engine.Search(ctx, req, anchorMs, searchAfter)
		if err == nil {
			s.hydrateResults(ctx, resp, viewerID, true)
			return resp, nil
		}
		log.Printf("search: elasticsearch query failed, falling back to mysql: %v", err)
		if cur != nil && cur.Engine == EngineElasticsearch && effectiveSort == SortRelevance {
			return nil, ErrCursorConflict
		}
		resp, err = s.repo.SearchFallback(ctx, req, cur)
		if err != nil {
			return nil, err
		}
		resp.Degraded = true
		s.hydrateResults(ctx, resp, viewerID, false)
		return resp, nil
	}

	// ES is unconfigured (or continuing a MySQL relevance cursor).
	if cur != nil && cur.Engine == EngineElasticsearch && effectiveSort == SortRelevance {
		return nil, ErrCursorConflict
	}
	resp, err = s.repo.SearchFallback(ctx, req, cur)
	if err != nil {
		return nil, err
	}
	// If ES is configured but we are continuing a degraded MySQL relevance cursor, keep Degraded=true.
	if s.engine != nil {
		resp.Degraded = true
	}
	s.hydrateResults(ctx, resp, viewerID, false)
	return resp, nil
}

func esSearchAfterFromCursor(cur Cursor, effectiveSort SortMode) []any {
	if len(cur.SearchAfter) > 0 {
		return cur.SearchAfter
	}
	if cur.LastID == 0 {
		return nil
	}
	switch effectiveSort {
	case SortLatest:
		return []any{cur.CreateTimeMs, cur.LastID}
	case SortHottest:
		return []any{cur.Popularity, cur.LastID}
	default:
		return nil
	}
}

func (s *Service) hydrateResults(ctx context.Context, resp *SearchVideosResponse, viewerID uint, hydrateCounts bool) {
	if resp == nil {
		return
	}
	if resp.Items == nil {
		resp.Items = []SearchVideoItem{}
	}
	if resp.Facets.Tags == nil {
		resp.Facets.Tags = []TagFacet{}
	}
	if len(resp.Items) == 0 {
		return
	}

	ids := make([]uint, len(resp.Items))
	for i, item := range resp.Items {
		ids[i] = item.ID
	}

	if hydrateCounts && s.repo != nil {
		if liveCounts, err := s.repo.BatchGetLiveCounts(ctx, ids); err == nil {
			for i := range resp.Items {
				if patch, ok := liveCounts[resp.Items[i].ID]; ok {
					resp.Items[i].LikesCount = patch.LikesCount
					resp.Items[i].Popularity = patch.Popularity
				}
			}
		}
	}

	if viewerID > 0 && s.likeRepo != nil {
		if likedMap, err := s.likeRepo.BatchGetLiked(ctx, ids, viewerID); err == nil {
			for i := range resp.Items {
				resp.Items[i].IsLiked = likedMap[resp.Items[i].ID]
			}
		}
	}
}
