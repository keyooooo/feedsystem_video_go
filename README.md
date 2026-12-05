# feedsystem_video_go

一个 Go + React 短视频应用（前端品牌 **GikGok**）。用户可以浏览推荐、热榜、榜单和关注流，发布视频，参与线程化评论和私信，并通过实时通知查看互动及举报处理结果。后端由 Gin API 和独立 Worker 两个进程组成，依赖 MySQL、Redis 和 RabbitMQ；公开部署支持阿里云 OSS 直传、CDN 或 OSS 签名播放、HTTPS Cookie 安全会话，以及基于 Eino 的评论审核 Agent。

## 快速启动

安装 Docker 和 Docker Compose 后，在仓库根目录拉起完整开发栈并检查 API 健康状态：

```bash
docker compose up -d --build --wait
docker compose ps
curl -fsS http://127.0.0.1:5173/api/healthz
```

| 入口 | 默认地址 |
| --- | --- |
| React 应用（Nginx 代理 `/api` 与 `/static`） | <http://127.0.0.1:5173> |
| Gin API（直连） | <http://127.0.0.1:8080> |
| RabbitMQ 管理台 | <http://127.0.0.1:15672>（默认账号见 [.env.example](.env.example)） |

首次启动后，可以在网页注册账号，通过 `/video` 发布第一个视频，点击“查看作品”确认播放，再回到首页确认作品出现在 Feed 中。开发栈默认走本地分片上传，不需要 OSS 或模型密钥。需要覆盖默认配置时，把 [.env.example](.env.example) 复制为根目录 `.env`；排查启动问题可运行 `docker compose logs --tail=100 backend worker`。

## 系统架构

```mermaid
flowchart LR
    Browser["浏览器"] --> Web["Nginx · React 19 + TypeScript"]
    Web -->|"/api 与 /static"| API["Go · Gin API"]
    API <-->|"业务数据、会话与 Outbox"| MySQL[("MySQL")]
    API <-->|"缓存、时间线、热榜与限流"| Redis[("Redis")]
    API <-->|"互动、时间线与通知事件"| MQ["RabbitMQ"]
    Worker["Go · Worker"] <-->|"互动与举报事件"| MQ
    Worker <-->|"异步落库、审核工单与处置"| MySQL
    Worker -->|"热度与审核广播"| Redis
    Worker -->|"Eino 取证与决策"| Model["可选模型服务"]
    API -->|"STS 授权、校验与播放签名"| Cloud["阿里云 OSS / CDN"]
    Browser -->|"文件直传与签名播放"| Cloud
```

| 业务链路 | 核心实现 |
| --- | --- |
| Feed 与播放 | 提供最新流、关注流、点赞排行、热榜和话题查询。Redis 负责全局时间线、实体缓存和热榜分钟窗聚合，MySQL 兜底回源；首页与详情页共享播放器组件，支持预加载与公开游客浏览。 |
| 发布与媒体 | 作品写入与时间线 Outbox 在同一 MySQL 事务提交，API 内的轮询器与消费者经 RabbitMQ 更新 Redis 时间线。开发态支持本地分片续传；生产启用 OSS 后，浏览器持短期 STS 凭据直传私有 Bucket，API 校验真实文件并绑定资产 ID，播放时按需签发 OSS V4 或阿里云 CDN A 类签名地址。 |
| 互动与通知 | 点赞、评论与关注事件由 API 写入 RabbitMQ，独立 Worker 异步落库并更新热度（MQ 异常时降级直写）。API 内的通知消费者持久化通知并通过 SSE 推送在线用户。评论支持线程化回复、点赞、`@username` 提及和折叠展开，私信按联系人查看。 |
| 账号与会话 | 支持注册、登录、资料编辑、头像与个人主页。开发环境沿用 JWT 与刷新令牌协议；公开 HTTPS 部署启用 `__Host-` HttpOnly 刷新 Cookie、MySQL 会话摘要和 15 分钟短期 Bearer access token。 |
| 评论审核 | 举报与审核 Outbox 同事务落库，Worker 幂等建单并通过 MySQL 租约驱动 Eino Agent 并发取证与只读补证。支持 `approved`（默认）、`threshold`（0.90 阈值演示）和 `shadow` 三种模式；审核员可在 `/moderation` 处置或改判，举报者可在 `/reports/:id` 和通知查看结果。 |

完整的模块拆分、20 张数据表、HTTP/SSE 接口与中间件设计见 [系统架构文档](docs/architecture.md)。

## 本地源码开发

本地源码开发需要 Go 1.26+、Node.js 24 和 Docker Compose。先在仓库根目录启动中间件：

```bash
docker compose up -d --wait mysql redis rabbitmq
```

再分别打开三个终端运行 API、Worker 和前端。先等 API 完成数据库自动迁移，再启动 Worker：

```bash
# 终端 1 · API
cd backend
CONFIG_PATH=configs/config.compose-local.yaml go run ./cmd
```

```bash
# 终端 2 · Worker
cd backend
CONFIG_PATH=configs/config.compose-local.yaml go run ./cmd/worker
```

```bash
# 终端 3 · React 接入本地 Go API
cd frontend
npm ci
API_PROXY_TARGET=http://127.0.0.1:8080 npm exec vite -- --mode test --port 5173 --strictPort
```

本机 Go 进程会自动读取 `backend/.env` 或当前终端环境变量；如果修改了中间件账号密码，保持 Go 进程与 Compose 配置一致。只想预览界面时，在 `frontend/` 运行 `npm run dev`，即可用仓库内置片源和本地模拟接口浏览；真实 OSS 联调使用 `npm run dev:oss`（默认端口 5174）。更多前端说明见 [前端开发指南](frontend/README.md)。

## 生产部署与质量验证

- 生产编排使用固定版本镜像：预发布默认通过 [compose.production.yml](compose.production.yml) 仅监听 `127.0.0.1:15174`，API 的 `/readyz` 同时探测 MySQL、Redis 和 RabbitMQ，pprof 在生产环境关闭。
- 公开 HTTPS 入口叠加 [deploy/compose.public.yml](deploy/compose.public.yml)，按 [生产环境变量模板](deploy/.env.production.example) 配置密钥、OSS 与域名，并同步启用前后端的 OSS 直传与安全 Cookie 会话。完整发布与回滚流程见 [生产部署手册](docs/deploy.md)。

从仓库根目录运行常用检查与离线审核冒烟：

```bash
(cd backend && go vet ./... && go test -race -count=1 ./...)
(cd frontend && npm ci && npx playwright install --with-deps chromium webkit && npm run verify)
(cd backend && go run ./cmd/moderation-eval -scripted -input internal/moderation/testdata/eval-smoke.jsonl)
```

自动化流水线由 [主 CI](.github/workflows/ci.yml)（Go 测试与漏洞扫描、生产镜像、前端 lint/单测/双浏览器回归、macOS WebKit 签名播放、Compose 部署冒烟）和 [审核端到端工作流](.github/workflows/moderation-e2e.yml)（隔离 MySQL/Redis/RabbitMQ 跑举报至处置闭环）共同守护。

## 文档导航

全仓文档集中索引见 [docs/README.md](docs/README.md)，也可按主题直接进入：

| 文档 | 内容 |
| --- | --- |
| [系统架构与接口全景](docs/architecture.md) | 进程拓扑、数据模型、全量 HTTP/SSE 路由、Redis/RabbitMQ 设计与代码入口映射 |
| [前端开发指南](frontend/README.md) | GikGok 页面路由、设计 Token、本地预览与联调、测试和镜像构建 |
| [OSS 直传与签名播放 API](docs/api/oss-upload.md) | STS 直传协议、配额、错误码、CORS/CSP 与阿里云 CDN A 类签名播放 |
| [HTTPS Cookie 安全会话](docs/api/session.md) | 同源 Cookie 协议、MySQL 会话摘要、刷新轮换与前端恢复机制 |
| [评论审核专题](docs/moderation/index.md) | 审核设计规格、运行模式、离线评测门槛与演示手册 |
| [生产部署与回滚手册](docs/deploy.md) | 镜像构建、环境变量、预发布数据恢复、公开 HTTPS 切流与回滚 |
| [协作规范与开发约定](AGENTS.md) | 按任务文档路由、协作红线与 `oil-dev` 快慢测约定 |
| [历史文档归档](docs/archive/README.md) | 早期 Vue 3 设计稿、React 迁移计划及阶段验收记录 |
