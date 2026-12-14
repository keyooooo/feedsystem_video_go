package search

import (
	"context"
	"errors"
	"feedsystem_video_go/internal/video"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	fullTextIndexName = "idx_videos_fulltext_ngram"
	minNgramRunes     = 2
	maxQueryTerms     = 8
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

// EnsureFullTextIndex idempotently creates the MySQL 8 InnoDB ngram FULLTEXT index
// across videos(title, description, username) for Chinese & English full-text search.
func EnsureFullTextIndex(db *gorm.DB) error {
	if db == nil {
		return errors.New("db is nil")
	}
	if db.Dialector.Name() != "mysql" {
		return nil
	}
	var count int64
	if err := db.Raw(
		`SELECT COUNT(*) FROM INFORMATION_SCHEMA.STATISTICS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'videos' AND INDEX_NAME = ?`,
		fullTextIndexName,
	).Scan(&count).Error; err != nil {
		return fmt.Errorf("check fulltext index %s: %w", fullTextIndexName, err)
	}
	if count > 0 {
		return nil
	}
	ddl := fmt.Sprintf(
		"ALTER TABLE `videos` ADD FULLTEXT INDEX `%s` (`title`, `description`, `username`) WITH PARSER ngram",
		fullTextIndexName,
	)
	if err := db.Exec(ddl).Error; err != nil {
		// Tolerate concurrent AutoMigrate racing to create the same index.
		if strings.Contains(strings.ToLower(err.Error()), "duplicate key name") {
			return nil
		}
		return fmt.Errorf("create fulltext index %s: %w", fullTextIndexName, err)
	}
	return nil
}

// BuildBooleanFullTextQuery sanitizes query terms into MySQL ngram BOOLEAN MODE phrase syntax
// (e.g. "Go 高并发" -> `+"Go" +"高并发"`). Only Unicode letters and numbers are kept inside
// phrase quotes so InnoDB's boolean lexer never hits 1064 errors on punctuation-only, backslash,
// or control-character inputs; unsafe or <2-rune terms fall back to escaped LIKE.
func BuildBooleanFullTextQuery(query string) (string, bool) {
	rawTerms := cappedTerms(query)
	if len(rawTerms) == 0 {
		return "", false
	}
	parts := make([]string, 0, len(rawTerms))
	for _, raw := range rawTerms {
		clean, ok := sanitizeBooleanTerm(raw)
		if !ok || utf8.RuneCountInString(clean) < minNgramRunes {
			return "", false
		}
		parts = append(parts, `+"`+clean+`"`)
	}
	return strings.Join(parts, " "), true
}

func sanitizeBooleanTerm(term string) (string, bool) {
	var b strings.Builder
	b.Grow(len(term))
	for _, r := range term {
		if unicode.IsControl(r) || r == '\\' {
			return "", false
		}
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			b.WriteRune(r)
		}
	}
	return b.String(), true
}

// CanUseFullText reports whether a query can be executed with MySQL's default 2-gram FULLTEXT parser.
// Single-character terms (len < 2 runes) fall back to LIKE because ngram_token_size defaults to 2.
func CanUseFullText(query string) bool {
	_, ok := BuildBooleanFullTextQuery(query)
	return ok
}

// Search executes video full-text search using MySQL 8 ngram FULLTEXT (for >=2-char queries)
// with automatic LIKE fallback for 1-char queries or InnoDB stopwords.
func (r *Repository) Search(ctx context.Context, req SearchVideosRequest, cur *Cursor) (*SearchVideosResponse, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("search repository db is nil")
	}

	effectiveSort := EffectiveSort(req.Sort, req.Query != "")
	useFullText := CanUseFullText(req.Query)
	if cur != nil {
		useFullText = cur.Mode == ModeFullText
	}

	resp, err := r.searchWithMode(ctx, req, effectiveSort, cur, useFullText)
	if err != nil {
		return nil, err
	}

	// If page 1 ngram FULLTEXT returned zero hits (e.g. English stopword like "the" or short token),
	// retry with LIKE so users never see false negatives.
	if useFullText && cur == nil && resp.Total == 0 && req.Query != "" {
		return r.searchWithMode(ctx, req, effectiveSort, nil, false)
	}
	return resp, nil
}

func (r *Repository) searchWithMode(
	ctx context.Context,
	req SearchVideosRequest,
	effectiveSort SortMode,
	cur *Cursor,
	useFullText bool,
) (*SearchVideosResponse, error) {
	baseQuery := r.buildBaseQuery(ctx, req, useFullText)

	// Compute topic facets BEFORE applying the selected tag filter so sibling tags remain visible.
	facets, err := r.computeTagFacets(ctx, baseQuery)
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
		if useFullText && req.Query != "" {
			if ftQuery, ok := BuildBooleanFullTextQuery(req.Query); ok {
				// Blend MySQL InnoDB ngram FULLTEXT relevance score with log1p(popularity).
				// Use clause.OrderBy{Expression: ...} because GORM's Order() ignores bare clause.Expr.
				pageQuery = pageQuery.Clauses(clause.OrderBy{
					Expression: gorm.Expr(
						"(MATCH(videos.title, videos.description, videos.username) AGAINST(? IN BOOLEAN MODE) * 10 + LN(1 + GREATEST(videos.popularity, 0))) DESC, videos.create_time DESC, videos.id DESC",
						ftQuery,
					),
				})
			} else {
				pageQuery = pageQuery.Order("videos.popularity DESC, videos.create_time DESC, videos.id DESC")
			}
		} else {
			pageQuery = pageQuery.Order("videos.popularity DESC, videos.create_time DESC, videos.id DESC")
		}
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
				Title:       BuildHighlight(v.Title, req.Query),
				Description: BuildHighlight(v.Description, req.Query),
			}
			if len(hl.Title) > 0 || len(hl.Description) > 0 {
				item.Highlight = hl
			}
		}
		items = append(items, item)
	}

	mode := ModeLike
	if useFullText {
		mode = ModeFullText
	}

	var nextCursor string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		nextCur := Cursor{
			Mode:         mode,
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
	}, nil
}

func (r *Repository) buildBaseQuery(ctx context.Context, req SearchVideosRequest, useFullText bool) *gorm.DB {
	q := r.db.WithContext(ctx).Model(&video.Video{}).Table("videos")
	if req.AuthorID > 0 {
		q = q.Where("videos.author_id = ?", req.AuthorID)
	}
	if req.Query == "" {
		return q
	}

	terms := cappedTerms(req.Query)
	if len(terms) == 0 {
		return q
	}

	if useFullText {
		if ftQuery, ok := BuildBooleanFullTextQuery(req.Query); ok {
			tagTerms := stripHashPrefixes(terms)
			return q.Where(
				"(MATCH(videos.title, videos.description, videos.username) AGAINST(? IN BOOLEAN MODE) OR EXISTS (SELECT 1 FROM video_tags vt JOIN tags t ON t.id = vt.tag_id WHERE vt.video_id = videos.id AND t.name IN ?))",
				ftQuery, tagTerms,
			)
		}
	}

	for _, term := range terms {
		pattern := "%" + EscapeLikePattern(term) + "%"
		tagPattern := "%" + EscapeLikePattern(strings.TrimPrefix(term, "#")) + "%"
		q = q.Where(
			"(videos.title LIKE ? ESCAPE '!' OR videos.description LIKE ? ESCAPE '!' OR videos.username LIKE ? ESCAPE '!' OR EXISTS (SELECT 1 FROM video_tags vt JOIN tags t ON t.id = vt.tag_id WHERE vt.video_id = videos.id AND t.name LIKE ? ESCAPE '!'))",
			pattern, pattern, pattern, tagPattern,
		)
	}
	return q
}

func cappedTerms(query string) []string {
	terms := SplitQueryTerms(query)
	if len(terms) > maxQueryTerms {
		return terms[:maxQueryTerms]
	}
	return terms
}

func stripHashPrefixes(terms []string) []string {
	out := make([]string, 0, len(terms))
	seen := make(map[string]bool, len(terms))
	for _, t := range terms {
		clean := strings.TrimPrefix(t, "#")
		if clean == "" {
			clean = t
		}
		if !seen[clean] {
			seen[clean] = true
			out = append(out, clean)
		}
	}
	return out
}

func (r *Repository) computeTagFacets(ctx context.Context, baseQuery *gorm.DB) ([]TagFacet, error) {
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
