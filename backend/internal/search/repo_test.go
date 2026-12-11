package search

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

type dryRunConnector struct{}

func (dryRunConnector) Connect(context.Context) (driver.Conn, error) {
	return nil, errors.New("dry-run connector must not dial")
}
func (dryRunConnector) Driver() driver.Driver { return nil }

func newDryRunRepo(t *testing.T) *Repository {
	t.Helper()
	sqlDB := sql.OpenDB(dryRunConnector{})
	t.Cleanup(func() { _ = sqlDB.Close() })

	db, err := gorm.Open(mysql.New(mysql.Config{
		Conn:                      sqlDB,
		SkipInitializeWithVersion: true,
	}), &gorm.Config{
		DryRun:               true,
		DisableAutomaticPing: true,
	})
	if err != nil {
		t.Fatalf("open dry-run gorm db: %v", err)
	}
	return NewRepository(db)
}

func TestRepository_BuildBaseFallbackQuery_UsesExistsEscapeAndTermCap(t *testing.T) {
	repo := newDryRunRepo(t)
	// 12 terms should be capped at maxFallbackTerms (8).
	q := repo.buildBaseFallbackQuery(context.Background(), SearchVideosRequest{
		Query:    "t1 t2 t3 t4 t5 t6 t7 t8 t9 t10 t11 t12",
		AuthorID: 7,
	})
	stmt := q.Find(&[]VideoDoc{}).Statement
	sqlStr := stmt.SQL.String()

	if !strings.Contains(sqlStr, "videos.author_id = ?") {
		t.Errorf("expected author_id filter in SQL: %s", sqlStr)
	}
	if !strings.Contains(sqlStr, "ESCAPE '!'") {
		t.Errorf("expected explicit ESCAPE '!' in SQL: %s", sqlStr)
	}
	if got := strings.Count(sqlStr, "EXISTS (SELECT 1 FROM video_tags"); got != maxFallbackTerms {
		t.Errorf("expected %d capped EXISTS clauses, got %d in SQL: %s", maxFallbackTerms, got, sqlStr)
	}
}
