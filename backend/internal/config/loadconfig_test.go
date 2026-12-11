package config

import "testing"

func TestApplyEnvOverrides_Elasticsearch(t *testing.T) {
	t.Setenv("ELASTICSEARCH_ENABLED", "true")
	t.Setenv("ELASTICSEARCH_ADDRESSES", "http://es1:9200, http://es2:9200")
	t.Setenv("ELASTICSEARCH_INDEX_ALIAS", "videos_custom")
	t.Setenv("ELASTICSEARCH_TIMEOUT_MS", "2500")

	cfg := DefaultLocalConfig()
	if !cfg.Elasticsearch.Enabled {
		t.Fatalf("expected Elasticsearch.Enabled=true")
	}
	if len(cfg.Elasticsearch.Addresses) != 2 || cfg.Elasticsearch.Addresses[0] != "http://es1:9200" || cfg.Elasticsearch.Addresses[1] != "http://es2:9200" {
		t.Fatalf("unexpected Elasticsearch.Addresses: %+v", cfg.Elasticsearch.Addresses)
	}
	if cfg.Elasticsearch.IndexAlias != "videos_custom" || cfg.Elasticsearch.TimeoutMs != 2500 {
		t.Fatalf("unexpected alias/timeout: %+v", cfg.Elasticsearch)
	}
}
