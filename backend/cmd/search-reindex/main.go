package main

import (
	"context"
	"feedsystem_video_go/internal/config"
	"feedsystem_video_go/internal/db"
	"feedsystem_video_go/internal/search"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/joho/godotenv"
)

func main() {
	configPath := flag.String("config", "", "path to config yaml (defaults to CONFIG_PATH or configs/config.yaml)")
	batchSize := flag.Int("batch", 500, "number of videos fetched and bulk-indexed per batch")
	pruneOld := flag.Bool("prune", false, "delete previous backing indices after alias swap")
	flag.Parse()

	if err := godotenv.Load(); err != nil {
		log.Println(".env not found; continuing")
	}

	path := *configPath
	if path == "" {
		path = os.Getenv("CONFIG_PATH")
	}
	if path == "" {
		path = "configs/config.yaml"
	}

	cfg, usedDefault, err := config.LoadLocalDev(path)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	if usedDefault {
		log.Printf("config file %s not found; using default local config", path)
	}

	// Explicit CLI invocation enables Elasticsearch even when disabled in config YAML.
	cfg.Elasticsearch.Enabled = true
	if len(cfg.Elasticsearch.Addresses) == 0 {
		cfg.Elasticsearch.Addresses = []string{"http://127.0.0.1:9200"}
	}
	if cfg.Elasticsearch.TimeoutMs < 10000 {
		cfg.Elasticsearch.TimeoutMs = 10000
	}

	sqlDB, err := db.NewDB(cfg.Database)
	if err != nil {
		log.Fatalf("connect mysql: %v", err)
	}
	defer db.CloseDB(sqlDB)

	esClient, err := search.NewClient(cfg.Elasticsearch)
	if err != nil {
		log.Fatalf("init elasticsearch client: %v", err)
	}

	ctx := context.Background()
	if err := esClient.Ping(ctx); err != nil {
		log.Fatalf("ping elasticsearch: %v", err)
	}

	repo := search.NewRepository(sqlDB)
	newIndex := fmt.Sprintf("%s_v%s", esClient.Alias(), time.Now().UTC().Format("20060102_150405"))
	log.Printf("creating new versioned index %s ...", newIndex)
	if err := esClient.CreateVersionedIndex(ctx, newIndex); err != nil {
		log.Fatalf("create versioned index: %v", err)
	}

	totalIndexed, lastScannedID, err := bulkCopyAfter(ctx, repo, esClient, newIndex, 0, *batchSize)
	if err != nil {
		log.Fatalf("bulk copy failed: %v", err)
	}

	if err := esClient.Refresh(ctx, newIndex); err != nil {
		log.Fatalf("refresh %s: %v", newIndex, err)
	}
	docCount, err := esClient.CountDocs(ctx, newIndex)
	if err != nil {
		log.Fatalf("count docs in %s: %v", newIndex, err)
	}
	log.Printf("indexed %d videos into %s (ES count=%d)", totalIndexed, newIndex, docCount)
	if docCount != int64(totalIndexed) {
		log.Fatalf("aborting alias swap: expected %d docs in %s, got %d", totalIndexed, newIndex, docCount)
	}

	oldIndices, err := esClient.SwapAlias(ctx, newIndex)
	if err != nil {
		log.Fatalf("swap alias %s -> %s: %v", esClient.Alias(), newIndex, err)
	}
	log.Printf("alias %q now points to %s (previous: %v)", esClient.Alias(), newIndex, oldIndices)

	// Catch-up scan for any videos published while the full bulk copy was running.
	caughtUp, _, err := bulkCopyAfter(ctx, repo, esClient, esClient.Alias(), lastScannedID, *batchSize)
	if err != nil {
		log.Fatalf("post-swap catch-up scan failed: %v", err)
	}
	if caughtUp > 0 {
		log.Printf("post-swap catch-up indexed %d newly published videos", caughtUp)
	}

	if *pruneOld {
		for _, old := range oldIndices {
			if old == newIndex {
				continue
			}
			if err := esClient.DeleteIndex(ctx, old); err != nil {
				log.Printf("warning: failed to delete old index %s: %v", old, err)
			} else {
				log.Printf("deleted old backing index %s", old)
			}
		}
	}
	log.Printf("reindex completed successfully")
}

func bulkCopyAfter(ctx context.Context, repo *search.Repository, esClient *search.Client, targetIndex string, afterID uint, batchSize int) (int, uint, error) {
	if batchSize <= 0 {
		batchSize = 500
	}
	total := 0
	lastID := afterID
	for {
		docs, err := repo.ListVideoDocsAfter(ctx, lastID, batchSize)
		if err != nil {
			return total, lastID, err
		}
		if len(docs) == 0 {
			break
		}
		if err := esClient.BulkIndex(ctx, targetIndex, docs); err != nil {
			return total, lastID, err
		}
		total += len(docs)
		lastID = docs[len(docs)-1].ID
		if len(docs) < batchSize {
			break
		}
	}
	return total, lastID, nil
}
