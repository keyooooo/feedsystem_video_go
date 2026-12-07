package config

import (
	"os"
	"strings"
)

const DefaultShowcaseNotice = "本站为个人求职项目展示站，依据非交互式备案合规要求，暂不开放注册、登录、视频发布、评论、点赞及私信等交互功能。"

type ShowcaseConfig struct {
	Enabled   bool
	Notice    string
	ICPRecord string
	MPSRecord string
	MPSCode   string
}

func LoadShowcaseConfig() ShowcaseConfig {
	notice := strings.TrimSpace(os.Getenv("PUBLIC_SHOWCASE_NOTICE"))
	if notice == "" {
		notice = DefaultShowcaseNotice
	}
	return ShowcaseConfig{
		Enabled:   strings.EqualFold(strings.TrimSpace(os.Getenv("PUBLIC_SHOWCASE_MODE")), "true"),
		Notice:    notice,
		ICPRecord: strings.TrimSpace(os.Getenv("SITE_ICP_RECORD")),
		MPSRecord: strings.TrimSpace(os.Getenv("SITE_MPS_RECORD")),
		MPSCode:   strings.TrimSpace(os.Getenv("SITE_MPS_CODE")),
	}
}
