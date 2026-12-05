# 历史文档归档

本目录存放项目演进过程中已完成或已被替代的早期设计稿、重构计划与单次验收记录，仅用于追溯历史决策与提交基线，**不再反映当前 `main` 分支的实现**。了解最新实现请查看 [docs/README.md](../README.md)。

| 归档文档 | 原始阶段与说明 | 替代文档 |
| --- | --- | --- |
| [legacy-design-vue3.md](legacy-design-vue3.md) | 早期 Vue 3 + 本地磁盘上传阶段的项目设计稿（配套旧截图位于 `picture/`） | [docs/architecture.md](../architecture.md) |
| [frontend-refactor-plan.md](frontend-refactor-plan.md) | Vue 3 迁移至 React 19 的分批重构计划与切流记录 | [frontend/README.md](../../frontend/README.md) |
| [frontend-release-review-2026-11-19.md](frontend-release-review-2026-11-19.md) | 2026-11-19 React 迁移合入前的单次发布评估（当时尚未启用 OSS 直传与安全 Cookie 会话） | [docs/deploy.md](../deploy.md)、[docs/api/session.md](../api/session.md) |
| [video-detail-profile-spec.md](video-detail-profile-spec.md) | 视频详情共享播放器与用户主页改版的单次功能需求规格（已合入主干） | [frontend/README.md](../../frontend/README.md) |
| [moderation-automation-plan.md](moderation-automation-plan.md) | 评论审核自动决策阶段开发计划与演示记录（第一阶段自动折叠与人工删除已合入主干） | [docs/moderation/CONTENT_MODERATION_SPEC.md](../moderation/CONTENT_MODERATION_SPEC.md) |
| [moderation-shadow-acceptance-2026-11-24.md](moderation-shadow-acceptance-2026-11-24.md) | 2026-11-24 影子审核与 2026-11-25 阈值模式隔离复验记录 | [docs/moderation/CONTENT_MODERATION_RUNBOOK.md](../moderation/CONTENT_MODERATION_RUNBOOK.md) |
