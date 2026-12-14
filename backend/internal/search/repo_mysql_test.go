package search

import (
	"context"
	"feedsystem_video_go/internal/video"
	"os"
	"testing"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func openMySQLSearchTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("SEARCH_TEST_MYSQL_DSN")
	if dsn == "" {
		dsn = os.Getenv("OSS_TEST_MYSQL_DSN")
	}
	if dsn == "" {
		t.Skip("set SEARCH_TEST_MYSQL_DSN or OSS_TEST_MYSQL_DSN to run MySQL ngram FULLTEXT integration tests")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open mysql: %v", err)
	}
	if err := db.AutoMigrate(&video.Video{}, &video.Tag{}, &video.VideoTag{}); err != nil {
		t.Fatalf("automigrate: %v", err)
	}
	if err := EnsureFullTextIndex(db); err != nil {
		t.Fatalf("EnsureFullTextIndex: %v", err)
	}
	// Idempotency check: second call must succeed cleanly.
	if err := EnsureFullTextIndex(db); err != nil {
		t.Fatalf("second EnsureFullTextIndex: %v", err)
	}
	return db
}

func TestMySQLNgramFullTextSearchIntegration(t *testing.T) {
	db := openMySQLSearchTestDB(t)
	ctx := context.Background()

	// Use a dedicated test author_id so this test stays isolated in shared CI databases.
	const testAuthorID uint = 987654
	t.Cleanup(func() {
		var ids []uint
		_ = db.Model(&video.Video{}).Where("author_id = ?", testAuthorID).Pluck("id", &ids).Error
		if len(ids) > 0 {
			_ = db.Where("video_id IN ?", ids).Delete(&video.VideoTag{}).Error
			_ = db.Where("id IN ?", ids).Delete(&video.Video{}).Error
		}
	})

	baseTime := time.Now().UTC().Truncate(time.Second)
	seedVideos := []struct {
		title string
		desc  string
		pop   int64
		tags  []string
		at    time.Time
	}{
		{
			title: "Go 语言高并发短视频架构实战 #Go #后端",
			desc:  "深入拆解 Outbox、RabbitMQ 与 MySQL 全文检索",
			pop:   50,
			tags:  []string{"Go", "后端"},
			at:    baseTime.Add(-3 * time.Minute),
		},
		{
			title: "React TypeScript 前端工程化指南 #前端 #React",
			desc:  "从零搭建响应式搜索结果页与关键词高亮",
			pop:   120,
			tags:  []string{"前端", "React"},
			at:    baseTime.Add(-2 * time.Minute),
		},
		{
			title: "周末城市里的光与咖啡探店 #生活",
			desc:  "记录高楼光影的轻松 Vlog",
			pop:   10,
			tags:  []string{"生活"},
			at:    baseTime.Add(-1 * time.Minute),
		},
	}

	for _, s := range seedVideos {
		v := video.Video{
			AuthorID:    testAuthorID,
			Username:    "ngram_tester",
			Title:       s.title,
			Description: s.desc,
			PlayURL:     "/static/test.mp4",
			CoverURL:    "/static/test.jpg",
			CreateTime:  s.at,
			LikesCount:  s.pop / 2,
			Popularity:  s.pop,
		}
		if err := db.Create(&v).Error; err != nil {
			t.Fatalf("seed video: %v", err)
		}
		for _, tagName := range s.tags {
			var tag video.Tag
			if err := db.Where("name = ?", tagName).FirstOrCreate(&tag, video.Tag{Name: tagName}).Error; err != nil {
				t.Fatalf("seed tag: %v", err)
			}
			if err := db.Create(&video.VideoTag{VideoID: v.ID, TagID: tag.ID}).Error; err != nil {
				t.Fatalf("seed video_tag: %v", err)
			}
		}
	}

	repo := NewRepository(db)

	// 1. Chinese ngram FULLTEXT search
	cnResp, err := repo.Search(ctx, SearchVideosRequest{
		Query:    "高并发 短视频",
		AuthorID: testAuthorID,
		Sort:     SortRelevance,
		Limit:    10,
	}, nil)
	if err != nil {
		t.Fatalf("Chinese FULLTEXT search failed: %v", err)
	}
	if cnResp.Total != 1 || len(cnResp.Items) != 1 || cnResp.Items[0].Title != seedVideos[0].title {
		t.Fatalf("expected 1 Chinese match, got total=%d items=%+v", cnResp.Total, cnResp.Items)
	}
	if len(cnResp.Facets.Tags) != 2 {
		t.Fatalf("expected 2 tag facets (Go, 后端), got %+v", cnResp.Facets.Tags)
	}

	// 2. English ngram FULLTEXT search
	enResp, err := repo.Search(ctx, SearchVideosRequest{
		Query:    "React TypeScript",
		AuthorID: testAuthorID,
		Sort:     SortRelevance,
		Limit:    10,
	}, nil)
	if err != nil {
		t.Fatalf("English FULLTEXT search failed: %v", err)
	}
	if enResp.Total != 1 || len(enResp.Items) != 1 || enResp.Items[0].Title != seedVideos[1].title {
		t.Fatalf("expected 1 English match, got total=%d items=%+v", enResp.Total, enResp.Items)
	}

	// 3. Single-character Chinese LIKE fallback ("光")
	singleResp, err := repo.Search(ctx, SearchVideosRequest{
		Query:    "光",
		AuthorID: testAuthorID,
		Sort:     SortLatest,
		Limit:    10,
	}, nil)
	if err != nil {
		t.Fatalf("single-char search failed: %v", err)
	}
	if singleResp.Total != 1 || singleResp.Items[0].Title != seedVideos[2].title {
		t.Fatalf("expected 1 match for '光', got total=%d items=%+v", singleResp.Total, singleResp.Items)
	}

	// 4. Tag filter keeps sibling facets visible and does not duplicate multi-tag rows
	tagResp, err := repo.Search(ctx, SearchVideosRequest{
		Tag:      "Go",
		AuthorID: testAuthorID,
		Sort:     SortHottest,
		Limit:    10,
	}, nil)
	if err != nil {
		t.Fatalf("tag filter search failed: %v", err)
	}
	if tagResp.Total != 1 || len(tagResp.Items) != 1 {
		t.Fatalf("expected 1 video for tag Go, got total=%d len=%d", tagResp.Total, len(tagResp.Items))
	}
	if len(tagResp.Facets.Tags) < 4 {
		t.Fatalf("expected sibling tag facets across author's videos, got %+v", tagResp.Facets.Tags)
	}

	// 5. Keyset pagination on SortHottest (limit=1 across 3 seeded videos, zero duplicates)
	p1, err := repo.Search(ctx, SearchVideosRequest{
		AuthorID: testAuthorID,
		Sort:     SortHottest,
		Limit:    1,
	}, nil)
	if err != nil || !p1.HasMore || len(p1.Items) != 1 || p1.Items[0].Popularity != 120 {
		t.Fatalf("page 1 hottest unexpected: %+v err=%v", p1, err)
	}
	cur1, err := DecodeCursor(p1.NextCursor)
	if err != nil {
		t.Fatalf("decode page 1 cursor: %v", err)
	}
	p2, err := repo.Search(ctx, SearchVideosRequest{
		AuthorID: testAuthorID,
		Sort:     SortHottest,
		Limit:    1,
	}, &cur1)
	if err != nil || !p2.HasMore || len(p2.Items) != 1 || p2.Items[0].Popularity != 50 {
		t.Fatalf("page 2 hottest unexpected: %+v err=%v", p2, err)
	}

	// 6. Punctuation-only, backslash, control-char, and CJK+punctuation queries must never raise MySQL 1064.
	for _, tricky := range []string{"...", "###", `foo\`, "ab\x00cd", "高并发！"} {
		if _, err := repo.Search(ctx, SearchVideosRequest{
			Query:    tricky,
			AuthorID: testAuthorID,
			Sort:     SortRelevance,
			Limit:    10,
		}, nil); err != nil {
			t.Fatalf("tricky query %q failed: %v", tricky, err)
		}
	}
}
