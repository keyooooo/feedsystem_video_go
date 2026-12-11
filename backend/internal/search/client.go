package search

import (
	"context"
	"errors"
	"feedsystem_video_go/internal/config"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/elastic/go-elasticsearch/v8"
)

const (
	defaultIndexAlias = "videos"
	defaultTimeout    = 1500 * time.Millisecond
)

// Client wraps the official Elasticsearch v8 low-level client with index alias and timeout defaults.
type Client struct {
	es      *elasticsearch.Client
	alias   string
	timeout time.Duration
}

// NewClient constructs an Elasticsearch client from config.
// When cfg.Enabled is false, it returns (nil, nil) so callers can cleanly fall back to MySQL.
func NewClient(cfg config.ElasticsearchConfig) (*Client, error) {
	return NewClientWithTransport(cfg, nil)
}

// NewClientWithTransport allows injecting a custom http.RoundTripper in tests.
func NewClientWithTransport(cfg config.ElasticsearchConfig, rt http.RoundTripper) (*Client, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	addrs := make([]string, 0, len(cfg.Addresses))
	for _, a := range cfg.Addresses {
		if trimmed := strings.TrimSpace(a); trimmed != "" {
			addrs = append(addrs, trimmed)
		}
	}
	if len(addrs) == 0 {
		return nil, errors.New("elasticsearch addresses are required when enabled")
	}

	alias := strings.TrimSpace(cfg.IndexAlias)
	if alias == "" {
		alias = defaultIndexAlias
	}
	timeout := defaultTimeout
	if cfg.TimeoutMs > 0 {
		timeout = time.Duration(cfg.TimeoutMs) * time.Millisecond
	}

	esCfg := elasticsearch.Config{
		Addresses: addrs,
		Username:  cfg.Username,
		Password:  cfg.Password,
		Transport: rt,
	}
	es, err := elasticsearch.NewClient(esCfg)
	if err != nil {
		return nil, fmt.Errorf("create elasticsearch client: %w", err)
	}
	return &Client{
		es:      es,
		alias:   alias,
		timeout: timeout,
	}, nil
}

func (c *Client) Alias() string {
	if c == nil || c.alias == "" {
		return defaultIndexAlias
	}
	return c.alias
}

func (c *Client) Timeout() time.Duration {
	if c == nil || c.timeout <= 0 {
		return defaultTimeout
	}
	return c.timeout
}

func (c *Client) withWriteTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	timeout := c.Timeout()
	if timeout < 10*time.Second {
		timeout = 10 * time.Second
	}
	return context.WithTimeout(ctx, timeout)
}

func (c *Client) Raw() *elasticsearch.Client {
	if c == nil {
		return nil
	}
	return c.es
}

// Ping verifies connectivity to the configured Elasticsearch cluster.
func (c *Client) Ping(ctx context.Context) error {
	if c == nil || c.es == nil {
		return errors.New("elasticsearch client is not initialized")
	}
	pingCtx, cancel := context.WithTimeout(ctx, c.Timeout())
	defer cancel()

	res, err := c.es.Ping(c.es.Ping.WithContext(pingCtx))
	if err != nil {
		return fmt.Errorf("elasticsearch ping: %w", err)
	}
	defer res.Body.Close()
	if res.IsError() {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
		return fmt.Errorf("elasticsearch ping status %d: %s", res.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}
