package http

import (
	"encoding/json"
	"feedsystem_video_go/internal/config"
	nethttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func buildShowcaseTestRouter(cfg config.ShowcaseConfig) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(ShowcaseReadOnlyMiddleware(cfg))
	ok := func(c *gin.Context) { c.JSON(nethttp.StatusOK, gin.H{"ok": true}) }

	r.GET("/healthz", ok)
	r.GET("/readyz", ok)
	r.GET("/site/config", siteConfigHandler(cfg))
	r.GET("/static/demo.mp4", ok)
	r.GET("/media/assets/abc123", ok)
	r.HEAD("/media/assets/abc123", ok)

	for _, path := range []string{
		"/account/findByID",
		"/account/findByUsername",
		"/account/getProfile",
		"/account/logout",
		"/account/register",
		"/account/login",
		"/account/refresh",
		"/account/changePassword",
		"/account/rename",
		"/account/uploadAvatar",
		"/account/applyAvatar",
		"/account/updateProfile",
		"/feed/listLatest",
		"/feed/listLikesCount",
		"/feed/listByPopularity",
		"/feed/listByTag",
		"/feed/listByFollowing",
		"/video/listByAuthorID",
		"/video/getDetail",
		"/video/publish",
		"/video/uploadVideo",
		"/video/chunk/init",
		"/uploads",
		"/uploads/123/complete",
		"/comment/listAll",
		"/comment/listThreads",
		"/comment/listReplies",
		"/comment/publish",
		"/comment/delete",
		"/comment/setLike",
		"/comment/reveal",
		"/like/like",
		"/like/unlike",
		"/social/follow",
		"/social/unfollow",
		"/message/send",
		"/message/list",
		"/report/create",
		"/moderation/list",
	} {
		r.POST(path, ok)
	}
	r.GET("/notification/stream", ok)
	r.GET("/moderation/stream", ok)
	return r
}

func TestShowcaseMiddlewareDisabledAllowsAll(t *testing.T) {
	cfg := config.ShowcaseConfig{
		Enabled:   false,
		Notice:    config.DefaultShowcaseNotice,
		ICPRecord: "粤ICP备2026188908号",
	}
	r := buildShowcaseTestRouter(cfg)

	for _, path := range []string{"/account/register", "/video/publish", "/comment/publish", "/message/send"} {
		req := httptest.NewRequest(nethttp.MethodPost, path, strings.NewReader("{}"))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != nethttp.StatusOK {
			t.Fatalf("disabled mode blocked %s with status %d", path, rec.Code)
		}
	}

	req := httptest.NewRequest(nethttp.MethodGet, "/site/config", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != nethttp.StatusOK {
		t.Fatalf("expected 200 from /site/config, got %d", rec.Code)
	}
	var got SiteConfigResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode /site/config: %v", err)
	}
	if got.ShowcaseMode {
		t.Fatalf("expected showcase_mode=false")
	}
	if got.ICPRecord != "粤ICP备2026188908号" {
		t.Fatalf("unexpected icp_record %q", got.ICPRecord)
	}
}

func TestShowcaseMiddlewareEnabledBlocksInteractiveAndAllowsReadOnly(t *testing.T) {
	cfg := config.ShowcaseConfig{
		Enabled:   true,
		Notice:    config.DefaultShowcaseNotice,
		ICPRecord: "粤ICP备2026188908号",
		MPSRecord: "粤公网安备 44010002000001号",
		MPSCode:   "44010002000001",
	}
	r := buildShowcaseTestRouter(cfg)

	allowed := []struct {
		method string
		path   string
	}{
		{nethttp.MethodGet, "/healthz"},
		{nethttp.MethodGet, "/readyz"},
		{nethttp.MethodGet, "/site/config"},
		{nethttp.MethodGet, "/static/demo.mp4"},
		{nethttp.MethodGet, "/media/assets/abc123"},
		{nethttp.MethodHead, "/media/assets/abc123"},
		{nethttp.MethodPost, "/account/findByID"},
		{nethttp.MethodPost, "/account/findByUsername"},
		{nethttp.MethodPost, "/account/getProfile"},
		{nethttp.MethodPost, "/account/logout"},
		{nethttp.MethodPost, "/feed/listLatest"},
		{nethttp.MethodPost, "/feed/listLikesCount"},
		{nethttp.MethodPost, "/feed/listByPopularity"},
		{nethttp.MethodPost, "/feed/listByTag"},
		{nethttp.MethodPost, "/video/listByAuthorID"},
		{nethttp.MethodPost, "/video/getDetail"},
		{nethttp.MethodPost, "/comment/listAll"},
		{nethttp.MethodPost, "/comment/listThreads"},
		{nethttp.MethodPost, "/comment/listReplies"},
	}
	for _, tc := range allowed {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader("{}"))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != nethttp.StatusOK {
			t.Fatalf("expected allowed %s %s to return 200, got %d (%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	blocked := []struct {
		method string
		path   string
	}{
		{nethttp.MethodPost, "/account/register"},
		{nethttp.MethodPost, "/account/login"},
		{nethttp.MethodPost, "/account/refresh"},
		{nethttp.MethodPost, "/account/changePassword"},
		{nethttp.MethodPost, "/account/rename"},
		{nethttp.MethodPost, "/account/uploadAvatar"},
		{nethttp.MethodPost, "/account/applyAvatar"},
		{nethttp.MethodPost, "/account/updateProfile"},
		{nethttp.MethodPost, "/feed/listByFollowing"},
		{nethttp.MethodPost, "/video/publish"},
		{nethttp.MethodPost, "/video/uploadVideo"},
		{nethttp.MethodPost, "/video/chunk/init"},
		{nethttp.MethodPost, "/uploads"},
		{nethttp.MethodPost, "/uploads/123/complete"},
		{nethttp.MethodPost, "/comment/publish"},
		{nethttp.MethodPost, "/comment/delete"},
		{nethttp.MethodPost, "/comment/setLike"},
		{nethttp.MethodPost, "/comment/reveal"},
		{nethttp.MethodPost, "/like/like"},
		{nethttp.MethodPost, "/like/unlike"},
		{nethttp.MethodPost, "/social/follow"},
		{nethttp.MethodPost, "/social/unfollow"},
		{nethttp.MethodPost, "/message/send"},
		{nethttp.MethodPost, "/message/list"},
		{nethttp.MethodPost, "/report/create"},
		{nethttp.MethodPost, "/moderation/list"},
		{nethttp.MethodGet, "/notification/stream"},
		{nethttp.MethodGet, "/moderation/stream"},
	}
	for _, tc := range blocked {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader("{}"))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != nethttp.StatusForbidden {
			t.Fatalf("expected blocked %s %s to return 403, got %d", tc.method, tc.path, rec.Code)
		}
		var payload map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode blocked response for %s: %v", tc.path, err)
		}
		if payload["code"] != ShowcaseReadOnlyCode {
			t.Fatalf("expected code %q for %s, got %q", ShowcaseReadOnlyCode, tc.path, payload["code"])
		}
		if payload["error"] != cfg.Notice {
			t.Fatalf("unexpected notice for %s: %q", tc.path, payload["error"])
		}
	}
}

func TestLoadShowcaseConfigFromEnv(t *testing.T) {
	t.Setenv("PUBLIC_SHOWCASE_MODE", "true")
	t.Setenv("PUBLIC_SHOWCASE_NOTICE", "自定义演示提示")
	t.Setenv("SITE_ICP_RECORD", "粤ICP备2026188908号")
	t.Setenv("SITE_MPS_RECORD", "粤公网安备 44010002000001号")
	t.Setenv("SITE_MPS_CODE", "44010002000001")

	cfg := config.LoadShowcaseConfig()
	if !cfg.Enabled || cfg.Notice != "自定义演示提示" || cfg.ICPRecord != "粤ICP备2026188908号" || cfg.MPSRecord != "粤公网安备 44010002000001号" || cfg.MPSCode != "44010002000001" {
		t.Fatalf("unexpected showcase config: %+v", cfg)
	}
}
