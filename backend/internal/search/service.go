package search

import (
	"context"
	"errors"
	"feedsystem_video_go/internal/apierror"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	defaultSearchLimit = 12
	maxSearchLimit     = 50
	maxQueryRunes      = 100
	maxTagRunes        = 100
)

// SearchStore abstracts MySQL full-text search execution for unit testing.
type SearchStore interface {
	Search(ctx context.Context, req SearchVideosRequest, cur *Cursor) (*SearchVideosResponse, error)
}

// LikeLookup abstracts per-viewer liked status hydration.
type LikeLookup interface {
	BatchGetLiked(ctx context.Context, videoIDs []uint, accountID uint) (map[uint]bool, error)
}

type Service struct {
	repo     SearchStore
	likeRepo LikeLookup
}

func NewService(repo SearchStore, likeRepo LikeLookup) *Service {
	return &Service{
		repo:     repo,
		likeRepo: likeRepo,
	}
}

// SearchVideos validates input, executes MySQL ngram full-text search, and hydrates per-viewer is_liked.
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

	resp, err := s.repo.Search(ctx, req, cur)
	if err != nil {
		return nil, err
	}
	s.hydrateLikes(ctx, resp, viewerID)
	return resp, nil
}

func (s *Service) hydrateLikes(ctx context.Context, resp *SearchVideosResponse, viewerID uint) {
	if resp == nil {
		return
	}
	if resp.Items == nil {
		resp.Items = []SearchVideoItem{}
	}
	if resp.Facets.Tags == nil {
		resp.Facets.Tags = []TagFacet{}
	}
	if len(resp.Items) == 0 || viewerID == 0 || s.likeRepo == nil {
		return
	}
	ids := make([]uint, len(resp.Items))
	for i, item := range resp.Items {
		ids[i] = item.ID
	}
	if likedMap, err := s.likeRepo.BatchGetLiked(ctx, ids, viewerID); err == nil {
		for i := range resp.Items {
			resp.Items[i].IsLiked = likedMap[resp.Items[i].ID]
		}
	}
}
