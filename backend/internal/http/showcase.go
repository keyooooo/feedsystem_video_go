package http

import (
	"feedsystem_video_go/internal/config"
	"net/http"
	stdpath "path"
	"strings"

	"github.com/gin-gonic/gin"
)

const ShowcaseReadOnlyCode = "SHOWCASE_READ_ONLY"

type SiteConfigResponse struct {
	ShowcaseMode bool   `json:"showcase_mode"`
	Notice       string `json:"notice"`
	ICPRecord    string `json:"icp_record,omitempty"`
	MPSRecord    string `json:"mps_record,omitempty"`
	MPSCode      string `json:"mps_code,omitempty"`
}

func isShowcaseAllowedRequest(method, rawPath string) bool {
	if method == http.MethodOptions {
		return true
	}
	cleanPath := stdpath.Clean("/" + strings.TrimSpace(rawPath))
	switch {
	case method == http.MethodGet && (cleanPath == "/healthz" || cleanPath == "/readyz" || cleanPath == "/site/config"):
		return true
	case (method == http.MethodGet || method == http.MethodHead) && strings.HasPrefix(cleanPath, "/static/"):
		return true
	case (method == http.MethodGet || method == http.MethodHead) && strings.HasPrefix(cleanPath, "/media/assets/"):
		return true
	case method == http.MethodPost:
		switch cleanPath {
		case "/account/findByID",
			"/account/findByUsername",
			"/account/getProfile",
			"/account/logout",
			"/feed/listLatest",
			"/feed/listLikesCount",
			"/feed/listByPopularity",
			"/feed/listByTag",
			"/video/listByAuthorID",
			"/video/getDetail",
			"/comment/listAll",
			"/comment/listThreads",
			"/comment/listReplies":
			return true
		}
	}
	return false
}

func ShowcaseReadOnlyMiddleware(cfg config.ShowcaseConfig) gin.HandlerFunc {
	if !cfg.Enabled {
		return func(c *gin.Context) { c.Next() }
	}
	return func(c *gin.Context) {
		if isShowcaseAllowedRequest(c.Request.Method, c.Request.URL.Path) {
			c.Next()
			return
		}
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"code":  ShowcaseReadOnlyCode,
			"error": cfg.Notice,
		})
	}
}

func siteConfigHandler(cfg config.ShowcaseConfig) gin.HandlerFunc {
	resp := SiteConfigResponse{
		ShowcaseMode: cfg.Enabled,
		Notice:       cfg.Notice,
		ICPRecord:    cfg.ICPRecord,
		MPSRecord:    cfg.MPSRecord,
		MPSCode:      cfg.MPSCode,
	}
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, resp)
	}
}
