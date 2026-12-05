# 项目文档目录

本目录汇总 `feedsystem_video_go`（前端品牌 GikGok）当前有效的技术与运维文档。所有专题文档以最新 `main` 代码为准，单源维护；早期设计稿与阶段验收记录统一收拢在 [历史归档](archive/README.md)。

## 文档总览

| 文档 | 适用读者 | 核心内容 |
| --- | --- | --- |
| [仓库总览](../README.md) | 所有人 | 项目定位、Docker 快速启动、本地源码联调与检查命令 |
| [系统架构与接口全景](architecture.md) | 后端 / 全栈 | 进程拓扑、20 张 MySQL 数据表、全量 HTTP/SSE 路由、Redis/RabbitMQ 与限流设计、代码入口映射 |
| [前端开发指南](../frontend/README.md) | 前端 / 全栈 | React 19 + TypeScript 路由结构、设计 Token、本地预览、真实联调与 Playwright 回归 |
| [OSS 直传与签名播放 API](api/oss-upload.md) | 全栈 / 运维 | 阿里云 OSS 直传协议、STS 最小权限、CDN A 类签名播放、CORS/CSP 与真实 Bucket 验收 |
| [HTTPS Cookie 安全会话](api/session.md) | 全栈 / 安全 | `__Host-` 刷新 Cookie 协议、MySQL 会话摘要、单活跃会话、CSRF 校验与前端恢复 |
| [评论审核与治理 Agent](moderation/index.md) | 全栈 / 算法 | 评论举报、并发取证、Eino Agent 决策工具、运行模式、离线评测与运行手册 |
| [生产部署与回滚手册](deploy.md) | 运维 / 发布 | 镜像构建、强密钥配置、预发布迁移验收、公开 HTTPS 入口与回滚流程 |
| [协作规范与开发约定](../AGENTS.md) | 开发者 / Agent | 按任务文档路由、协作红线与 `oil-dev` 测试控频约定 |
| [历史文档归档](archive/README.md) | 历史追溯 | 早期 Vue 3 设计稿、React 重构计划、2026-11 阶段评估与验收记录 |

## 按角色推荐阅读路线

- **新人本地跑通**：[仓库总览](../README.md) → [系统架构与接口全景](architecture.md)
- **后端功能开发**：[系统架构与接口全景](architecture.md) → 按改动领域查阅 [OSS 直传](api/oss-upload.md) / [安全会话](api/session.md) / [评论审核](moderation/index.md)
- **前端界面开发**：[前端开发指南](../frontend/README.md) → [前端协作约定](../frontend/AGENTS.md)
- **上线与排障**：[生产部署与回滚手册](deploy.md) → [OSS 直传](api/oss-upload.md) → [安全会话](api/session.md)
