package search

import (
	"context"
	"errors"
	"feedsystem_video_go/internal/video"
	"strings"
	"time"

	"gorm.io/gorm"
)

type Repository struct {
	db *gorm.DB
}

func NewRepository(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

type videoTagRow struct {
	VideoID uint   `gorm:"column:video_id"`
	TagName string `gorm:"column:tag_name"`
}

// GetVideoDoc loads a single video and its tags from MySQL as an ES VideoDoc.
// Returns (nil, false, nil) when the video does not exist.
func (r *Repository) GetVideoDoc(ctx context.Context, videoID uint) (*VideoDoc, bool, error) {
	if r == nil || r.db == nil {
		return nil, false, errors.New("search repository db is nil")
	}
	var v video.Video
	if err := r.db.WithContext(ctx).First(&v, videoID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	tagMap, err := r.loadTagsForVideos(ctx, []uint{v.ID})
	if err != nil {
		return nil, false, err
	}
	doc := toVideoDoc(v, tagMap[v.ID])
	return &doc, true, nil
}

// ListVideoDocsAfter fetches a batch of videos with ID > afterID ordered by ID ASC (for bulk reindex & catch-up).
func (r *Repository) ListVideoDocsAfter(ctx context.Context, afterID uint, limit int) ([]VideoDoc, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("search repository db is nil")
	}
	if limit <= 0 {
		limit = 500
	}
	var videos []video.Video
	if err := r.db.WithContext(ctx).
		Model(&video.Video{}).
		Where("id > ?", afterID).
		Order("id ASC").
		Limit(limit).
		Find(&videos).Error; err != nil {
		return nil, err
	}
	if len(videos) == 0 {
		return nil, nil
	}
	ids := make([]uint, len(videos))
	for i, v := range videos {
		ids[i] = v.ID
	}
	tagMap, err := r.loadTagsForVideos(ctx, ids)
	if err != nil {
		return nil, err
	}
	docs := make([]VideoDoc, 0, len(videos))
	for _, v := range videos {
		docs = append(docs, toVideoDoc(v, tagMap[v.ID]))
	}
	return docs, nil
}

// ListCounterSnapshotsAfter fetches lightweight (id, likes_count, popularity) rows for diff-based ES counter refresh.
func (r *Repository) ListCounterSnapshotsAfter(ctx context.Context, afterID uint, limit int) ([]CounterPatch, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("search repository db is nil")
	}
	if limit <= 0 {
		limit = 500
	}
	type row struct {
		ID         uint  `gorm:"column:id"`
		LikesCount int64 `gorm:"column:likes_count"`
		Popularity int64 `gorm:"column:popularity"`
	}
	var rows []row
	if err := r.db.WithContext(ctx).
		Model(&video.Video{}).
		Select("id, likes_count, popularity").
		Where("id > ?", afterID).
		Order("id ASC").
		Limit(limit).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	patches := make([]CounterPatch, len(rows))
	for i, r := range rows {
		patches[i] = CounterPatch{
			ID:         r.ID,
			LikesCount: r.LikesCount,
			Popularity: r.Popularity,
		}
	}
	return patches, nil
}

// BatchGetLiveCounts fetches current MySQL likes_count and popularity for a page of search results.
func (r *Repository) BatchGetLiveCounts(ctx context.Context, videoIDs []uint) (map[uint]CounterPatch, error) {
	result := make(map[uint]CounterPatch, len(videoIDs))
	if r == nil || r.db == nil || len(videoIDs) == 0 {
		return result, nil
	}
	type row struct {
		ID         uint  `gorm:"column:id"`
		LikesCount int64 `gorm:"column:likes_count"`
		Popularity int64 `gorm:"column:popularity"`
	}
	var rows []row
	if err := r.db.WithContext(ctx).
		Model(&video.Video{}).
		Select("id, likes_count, popularity").
		Where("id IN ?", videoIDs).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		result[r.ID] = CounterPatch{
			ID:         r.ID,
			LikesCount: r.LikesCount,
			Popularity: r.Popularity,
		}
	}
	return result, nil
}

// SearchFallback executes video search against MySQL when ES is unconfigured or unavailable.
// It avoids JOIN row duplication by using EXISTS subqueries and mirrors ES post_filter facet semantics.
func (r *Repository) SearchFallback(ctx context.Context, req SearchVideosRequest, cur *Cursor) (*SearchVideosResponse, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("search repository db is nil")
	}

	effectiveSort := EffectiveSort(req.Sort, req.Query != "")
	baseQuery := r.buildBaseFallbackQuery(ctx, req)

	// Facets are computed on the query BEFORE applying the selected tag (mirroring ES post_filter).
	facets, err := r.computeFallbackTagFacets(ctx, baseQuery)
	if err != nil {
		return nil, err
	}

	filtered := baseQuery.Session(&gorm.Session{})
	if req.Tag != "" {
		filtered = filtered.Where(
			"EXISTS (SELECT 1 FROM video_tags vt JOIN tags t ON t.id = vt.tag_id WHERE vt.video_id = videos.id AND t.name = ?)",
			req.Tag,
		)
	}

	var total int64
	if err := filtered.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return nil, err
	}

	pageQuery := filtered.Session(&gorm.Session{})
	switch effectiveSort {
	case SortHottest:
		pageQuery = pageQuery.Order("videos.popularity DESC, videos.id DESC")
		if cur != nil && cur.LastID > 0 {
			pageQuery = pageQuery.Where(
				"(videos.popularity < ?) OR (videos.popularity = ? AND videos.id < ?)",
				cur.Popularity, cur.Popularity, cur.LastID,
			)
		}
	case SortLatest:
		pageQuery = pageQuery.Order("videos.create_time DESC, videos.id DESC")
		if cur != nil && cur.LastID > 0 {
			ct := time.UnixMilli(cur.CreateTimeMs)
			pageQuery = pageQuery.Where(
				"(videos.create_time < ?) OR (videos.create_time = ? AND videos.id < ?)",
				ct, ct, cur.LastID,
			)
		}
	default:
		pageQuery = pageQuery.Order("videos.popularity DESC, videos.create_time DESC, videos.id DESC")
		if cur != nil && cur.Offset > 0 {
			pageQuery = pageQuery.Offset(cur.Offset)
		}
	}

	var rows []video.Video
	if err := pageQuery.Limit(req.Limit + 1).Find(&rows).Error; err != nil {
		return nil, err
	}

	hasMore := len(rows) > req.Limit
	if hasMore {
		rows = rows[:req.Limit]
	}

	ids := make([]uint, len(rows))
	for i, v := range rows {
		ids[i] = v.ID
	}
	tagMap, err := r.loadTagsForVideos(ctx, ids)
	if err != nil {
		return nil, err
	}

	items := make([]SearchVideoItem, 0, len(rows))
	for _, v := range rows {
		tags := tagMap[v.ID]
		if tags == nil {
			tags = []string{}
		}
		item := SearchVideoItem{
			ID:          v.ID,
			Author:      SearchAuthor{ID: v.AuthorID, Username: v.Username},
			Title:       v.Title,
			Description: v.Description,
			PlayURL:     v.PlayURL,
			CoverURL:    v.CoverURL,
			CreateTime:  v.CreateTime.Unix(),
			LikesCount:  v.LikesCount,
			Popularity:  v.Popularity,
			Tags:        tags,
		}
		if req.Query != "" {
			hl := &VideoHighlight{
				Title:       BuildFallbackHighlight(v.Title, req.Query),
				Description: BuildFallbackHighlight(v.Description, req.Query),
			}
			if len(hl.Title) > 0 || len(hl.Description) > 0 {
				item.Highlight = hl
			}
		}
		items = append(items, item)
	}

	var nextCursor string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		nextCur := Cursor{
			Engine:       EngineMySQL,
			Sort:         effectiveSort,
			CreateTimeMs: last.CreateTime.UnixMilli(),
			Popularity:   last.Popularity,
			LastID:       last.ID,
		}
		if effectiveSort == SortRelevance {
			prevOffset := 0
			if cur != nil {
				prevOffset = cur.Offset
			}
			nextCur.Offset = prevOffset + len(rows)
		}
		nextCursor = EncodeCursor(nextCur)
	}

	return &SearchVideosResponse{
		Items:      items,
		Total:      total,
		HasMore:    hasMore,
		NextCursor: nextCursor,
		Facets:     SearchFacets{Tags: facets},
		Engine:     EngineMySQL,
		Degraded:   false,
	}, nil
}

const maxFallbackTerms = 8

func (r *Repository) buildBaseFallbackQuery(ctx context.Context, req SearchVideosRequest) *gorm.DB {
	q := r.db.WithContext(ctx).Model(&video.Video{}).Table("videos")
	if req.AuthorID > 0 {
		q = q.Where("videos.author_id = ?", req.AuthorID)
	}
	terms := SplitQueryTerms(req.Query)
	if len(terms) > maxFallbackTerms {
		terms = terms[:maxFallbackTerms]
	}
	for _, term := range terms {
		pattern := "%" + EscapeLikePattern(term) + "%"
		q = q.Where(
			"(videos.title LIKE ? ESCAPE '!' OR videos.description LIKE ? ESCAPE '!' OR videos.username LIKE ? ESCAPE '!' OR EXISTS (SELECT 1 FROM video_tags vt JOIN tags t ON t.id = vt.tag_id WHERE vt.video_id = videos.id AND t.name LIKE ? ESCAPE '!'))",
			pattern, pattern, pattern, pattern,
		)
	}
	return q
}

func (r *Repository) computeFallbackTagFacets(ctx context.Context, baseQuery *gorm.DB) ([]TagFacet, error) {
	sub := baseQuery.Session(&gorm.Session{}).Select("videos.id")
	var rows []TagFacet
	if err := r.db.WithContext(ctx).
		Table("video_tags vt").
		Select("t.name AS name, COUNT(DISTINCT vt.video_id) AS count").
		Joins("JOIN tags t ON t.id = vt.tag_id").
		Where("vt.video_id IN (?)", sub).
		Group("t.name").
		Order("count DESC, t.name ASC").
		Limit(10).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	if rows == nil {
		return []TagFacet{}, nil
	}
	return rows, nil
}

func (r *Repository) loadTagsForVideos(ctx context.Context, videoIDs []uint) (map[uint][]string, error) {
	tagMap := make(map[uint][]string, len(videoIDs))
	if len(videoIDs) == 0 {
		return tagMap, nil
	}
	var rows []videoTagRow
	if err := r.db.WithContext(ctx).
		Table("video_tags vt").
		Select("vt.video_id AS video_id, t.name AS tag_name").
		Joins("JOIN tags t ON t.id = vt.tag_id").
		Where("vt.video_id IN ?", videoIDs).
		Order("vt.id ASC").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		tagMap[row.VideoID] = append(tagMap[row.VideoID], row.TagName)
	}
	return tagMap, nil
}

// EscapeLikePattern escapes LIKE wildcards using '!' as an explicit, cross-dialect ESCAPE char.
func EscapeLikePattern(s string) string {
	replacer := strings.NewReplacer(
		"!", "!!",
		"%", "!%",
		"_", "!_",
	)
	return replacer.Replace(s)
}

func toVideoDoc(v video.Video, tags []string) VideoDoc {
	if tags == nil {
		tags = []string{}
	}
	return VideoDoc{
		ID:          v.ID,
		AuthorID:    v.AuthorID,
		Username:    v.Username,
		Title:       v.Title,
		Description: v.Description,
		Tags:        tags,
		PlayURL:     v.PlayURL,
		CoverURL:    v.CoverURL,
		CreateTime:  v.CreateTime.UnixMilli(),
		LikesCount:  v.LikesCount,
		Popularity:  v.Popularity,
	}
}
