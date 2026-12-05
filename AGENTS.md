# AGENTS.md

本文件是 `feedsystem_video_go`（前端品牌 GikGok）的仓库协作入口与规范路由。常规开发按下方路由表按需读取专题文档，不在多个文件间重复抄写同一套细则。

## 一、核心目录与按任务规范路由

| 目录 | 职责 |
| --- | --- |
| `backend/cmd` | Gin API（`cmd/main.go`）、独立 Worker（`cmd/worker`）与审核离线评测（`cmd/moderation-eval`）进程入口 |
| `backend/internal` | 账号、视频、Feed、社交、私信、OSS 直传、评论审核与中间件（MySQL、Redis、RabbitMQ、JWT、限流） |
| `frontend/src` | React 19 + TypeScript 页面（`src/react`）、API 客户端（`src/api`）与会话存储（`src/session`） |
| `frontend/e2e` | Playwright 浏览器回归测试（Chromium / WebKit）与合成媒体夹具 |
| `deploy/` | 生产镜像构建脚本、公开 HTTPS Compose 覆盖、Nginx 模板与部署冒烟脚本 |
| `docs/` | 系统架构、接口协议、生产部署、评论审核专题与历史归档 |

执行特定领域任务前，先读对应权威文档：

| 任务类型 | 先读文档 |
| --- | --- |
| 了解整体架构、数据表、全量路由、Redis 与 RabbitMQ 设计 | [docs/architecture.md](docs/architecture.md) |
| 修改前端页面、样式、交互、路由或播放器 | [frontend/AGENTS.md](frontend/AGENTS.md)、[frontend/README.md](frontend/README.md) |
| 涉及 OSS 直传、STS 签发、CDN 播放签名或媒体路由 | [docs/api/oss-upload.md](docs/api/oss-upload.md) |
| 涉及登录态、刷新令牌或 HTTPS Cookie 安全会话 | [docs/api/session.md](docs/api/session.md) |
| 涉及评论举报、审核台、Eino Agent 或离线评测 | [docs/moderation/index.md](docs/moderation/index.md) |
| 涉及镜像构建、预发布迁移、公开 HTTPS 或回滚 | [docs/deploy.md](docs/deploy.md) |

## 二、全局协作与发布红线

1. **走分支与 PR 合入**：从最新 `origin/main` 切干净分支开发，经 CI 通过后合并回 `main`；严禁直接 push `main`。
2. **禁止提交敏感凭据与本地产物**：不要把数据库密码、JWT 密钥、云 AK/SK、模型 API Key、`.env`、`.e2e-accounts.local` 或构建日志提交到仓库。
3. **行为变更配测试，禁止虚报验证**：每个逻辑变更都应附带新增或更新的行为测试；未实际执行的检查（如未跑 WebKit 或容器冒烟）必须如实说明，不得描述为通过。
4. **控频验证**：编码途中只跑编译、类型检查或模块级快测；完整 E2E、审核真实中间件集成与容器冒烟留到收尾或合并前统一执行。
5. **单源文档与体积控制**：新建源码文件尽量不超过 400 行、单文件上限 500 行；专题规则只维护在对应文档，不重复抄回本文件。

## 三、常用入口命令

- 启动完整开发栈：`docker compose up -d --build --wait`
- 仅启动开发中间件：`docker compose up -d --wait mysql redis rabbitmq`
- 本机启动 API / Worker（在 `backend/` 下）：`CONFIG_PATH=configs/config.compose-local.yaml go run ./cmd`、`CONFIG_PATH=configs/config.compose-local.yaml go run ./cmd/worker`
- 前端本地预览 / 接本地 API（在 `frontend/` 下）：`npm run dev`、`API_PROXY_TARGET=http://127.0.0.1:8080 npm exec vite -- --mode test --port 5173 --strictPort`
- 审核离线脚本冒烟（在 `backend/` 下）：`go run ./cmd/moderation-eval -scripted -input internal/moderation/testdata/eval-smoke.jsonl`

## 开发约定（oil-dev）

- 快测：`cd backend && go test -count=1 ./internal/{target}`、`cd frontend && npx vitest run {target}`
- 重测：`cd backend && go test -race -count=1 -tags=moderation_e2e -timeout=90s ./internal/moderation`、`cd frontend && npm run test:e2e`、`bash frontend/scripts/container-smoke.sh`、`bash deploy/compose-smoke.sh`
- 门禁：`cd backend && go vet ./... && go test -race -count=1 ./...`、`cd frontend && npm run lint && npm run typecheck && npm test && npm run build`
- 高风险：`backend/internal/auth/**`、`backend/internal/middleware/jwt/**`、`backend/internal/upload/**`、`backend/internal/moderation/**`、`backend/internal/db/**`、`frontend/src/session/**`、`deploy/**`、`compose.production.yml`
- 禁改：`frontend/dist/`、`backend/.run/`
- 重构建：`backend/Dockerfile`、`frontend/Dockerfile`、`deploy/mysql.Dockerfile`
- 文件上限：`500`
