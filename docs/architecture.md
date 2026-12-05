# 系统架构与接口全景

本文档反映 `feedsystem_video_go` 当前 `main` 分支的完整实现，覆盖进程拓扑、数据模型、HTTP/SSE 接口、缓存与消息队列设计，以及核心模块代码入口。

## 一、技术栈与进程拓扑

| 维度 | 组件与版本 | 职责 |
| --- | --- | --- |
| 后端语言与框架 | Go 1.26、Gin、GORM | 业务接口、路由鉴权、数据库迁移与异步任务执行 |
| 数据库 | MySQL（开发 8.0 / 生产 8.4 LTS） | 账号、视频、互动、私信、通知、上传会话与审核全量持久化 |
| 缓存与限流 | Redis 7 | 鉴权缓存、Feed 时间线、实体与详情缓存、分钟窗热榜、滑动限流与审核广播 |
| 消息队列 | RabbitMQ（开发 3 / 生产 4.4） | 互动异步落库、热度增量、发布时间线与审核举报建单，配合死信交换机 `dlx.events` |
| 对象存储与播放 | 本地磁盘 / 阿里云 OSS + STS + 可选 CDN | 开发态本地分片上传；生产态浏览器直传私有 Bucket，API 按需签发 OSS V4 或 CDN A 类播放地址 |
| 审核 Agent | CloudWeGo Eino（`compose.Graph` + `ToolsNode`） | 并发取证、受限只读补证与结构化终结决策（支持火山方舟 OpenAI 兼容模型与脚本化模型桩） |
| 前端与网关 | React 19、TypeScript、Vite 7、React Router 7、Zustand 5、Nginx | 品牌名 GikGok；Nginx 托管静态构建产物，代理 `/api` 与 `/static`，生产叠加 HTTPS 与安全响应头 |

系统由两个 Go 进程和前端 Nginx 协同运行：

- **API 进程（`backend/cmd/main.go`）**：启动时执行 GORM `AutoMigrate`，提供全部业务 HTTP 与 SSE 接口；进程内同时运行视频发布 `OutboxPoller`、时间线消费者 `TimelineConsumer`、通知消费者 `NotificationWorker`（驱动 `SSEHub`）以及开启 OSS 直传时的孤立资产清理任务。
- **Worker 进程（`backend/cmd/worker/main.go`）**：为社交、点赞、评论、热度与审核举报分别维护独立 AMQP Channel（断开后自动重连），运行 `SocialWorker`、`LikeWorker`、`CommentWorker`、`PopularityWorker`，以及评论审核的 Outbox 投递、幂等建单与 MySQL 租约执行循环。
- **离线评测工具（`backend/cmd/moderation-eval`）**：独立 CLI，复用生产 Eino 图与 Go 资格校验规则，用于脚本化冒烟、标注表导出导入、留出集离线评估与放量配置校验。

## 二、数据模型（MySQL）

API 启动时在 `backend/internal/db/db.go` 自动迁移以下 20 张核心表，按业务域划分：

| 业务域 | 核心表 / GORM 模型 | 说明 |
| --- | --- | --- |
| 账号与会话 | `accounts`（`account.Account`） | 账号资料、头像地址、密码哈希及会话令牌摘要 |
| 视频与话题 | `videos`、`tags`、`video_tags`、`outbox_msgs` | 作品元数据、发布时提取的 `#话题` 关联，以及与作品同事务写入的时间线 Outbox |
| 互动与关系 | `likes`、`comments`、`comment_likes`、`socials` | 视频点赞、线程化评论（含治理折叠状态与版本）、评论点赞与关注关系 |
| 私信与通知 | `messages`、`notifications` | 点对点私信记录与互动/审核结果通知（含去重键） |
| 媒体直传 | `upload_sessions`（`upload.Session`） | OSS 直传会话、staging/资产 Key、生命周期状态与过期时间 |
| 评论审核 | `moderation_reports`、`moderation_outbox`、`moderation_cases`、`moderation_reviewers`、`moderation_suggestion_views`、`moderation_decisions`、`moderation_shadow_runs`、`moderation_rollouts` | 举报受理、审核 Outbox、带租约与版本的工单、审核员名单、建议查看记录、处置审计、Agent 运行快照与放量配置 |

## 三、HTTP 与 SSE 接口全景

浏览器经 Nginx 的 `/api` 前缀访问后端；直连 Gin（默认 `8080`）时去掉 `/api` 前缀。鉴权分为三档：公开、`SoftJWTAuth`（可匿名，携带有效令牌时附带登录态）和 `JWTAuth`（强制登录）。

### 1. 健康检查与静态资源

| 方法与路径 | 鉴权 | 说明 |
| --- | --- | --- |
| `GET /healthz` | 公开 | 进程存活探针 |
| `GET /readyz` | 公开（仅生产模式注册） | 检查 MySQL、Redis 与 RabbitMQ 连通性 |
| `GET /static/*` | 公开 | 访问历史本地上传目录 `./.run/uploads` |

### 2. 账号与会话

| 方法与路径 | 鉴权 | 限流 / 模式说明 |
| --- | --- | --- |
| `POST /account/register` | 公开 | IP 限流 5 次/小时 |
| `POST /account/login` | 公开 | IP 限流 10 次/分钟；安全会话模式同时下发 `__Host-` 刷新 Cookie |
| `POST /account/refresh` | 公开 / 同源 Cookie | IP 限流 30 次/分钟；详见 [HTTPS Cookie 安全会话](api/session.md) |
| `POST /account/logout` | 视会话模式 | 安全会话模式凭同源刷新 Cookie 注销；传统模式需 `JWTAuth` |
| `POST /account/changePassword` | 公开（校验旧密码） | 改密后撤销全部活跃会话 |
| `POST /account/findByID`、`POST /account/findByUsername`、`POST /account/getProfile` | 公开 | 查询公开账号信息与主页聚合统计 |
| `POST /account/rename` | `JWTAuth` | 修改用户名并刷新登录凭据 |
| `POST /account/uploadAvatar`、`POST /account/updateProfile` | `JWTAuth` | 本地存储模式使用；启用 OSS 后头像改走 `POST /account/applyAvatar`，资料更新仅更新 `bio` |

### 3. Feed 流

| 方法与路径 | 鉴权 | 说明 |
| --- | --- | --- |
| `POST /feed/listLatest` | `SoftJWTAuth` | 最新流；Redis `feed:global_timeline` 热时间线 + MySQL 冷数据拼接，基于 `latest_time` 游标分页 |
| `POST /feed/listByPopularity` | `SoftJWTAuth` | 热榜流；优先合并 Redis 分钟窗生成快照并按 `as_of + offset` 分页，Redis 不可用时回退 MySQL 复合游标 |
| `POST /feed/listLikesCount` | `SoftJWTAuth` | 点赞排行；MySQL `likes_count + id` 复合游标分页 |
| `POST /feed/listByTag` | `SoftJWTAuth` | 按 `#话题` 标签查询视频 |
| `POST /feed/listByFollowing` | `JWTAuth` | 关注流；按关注关系聚合，支持 Redis 短缓存与互斥回源 |

### 4. 视频、上传与媒体播放

| 方法与路径 | 鉴权 | 模式说明 |
| --- | --- | --- |
| `POST /video/listByAuthorID` | `SoftJWTAuth` | 作者作品列表，登录态批量附带访问者 `is_liked` |
| `POST /video/getDetail` | 公开 | 视频详情，带 Redis 缓存与防击穿互斥锁 |
| `POST /video/publish` | `JWTAuth` | 本地模式传 `play_url`/`cover_url`；OSS 模式传 `video_asset_id`/`cover_asset_id` |
| `POST /video/uploadVideo`、`POST /video/uploadCover` | `JWTAuth` | 仅本地模式（`OSS_DIRECT_UPLOAD` 未启用） |
| `POST /video/chunk/init`、`/upload`、`/status`、`/complete` | `JWTAuth` | 仅本地模式；5 MiB 分片与 MD5 断点续传 |
| `POST /uploads`、`GET /uploads/:id`、`POST /uploads/:id/credentials`、`/complete`、`/cancel` | `JWTAuth` | 仅 OSS 直传模式；完整协议见 [OSS 直传 API](api/oss-upload.md) |
| `GET /media/assets/:id`、`HEAD /media/assets/:id` | 公开（校验资产可见性） | 仅 OSS 直传模式；307 跳转短期签名地址，加 `?resolve=1` 返回 JSON |

### 5. 点赞、评论、社交、私信与通知

| 方法与路径 | 鉴权 | 限流与说明 |
| --- | --- | --- |
| `POST /like/like`、`POST /like/unlike` | `JWTAuth` | 账号限流 30 次/分钟；MQ 异步落库与热度更新，失败降级直写 |
| `POST /like/isLiked`、`POST /like/listMyLikedVideos` | `JWTAuth` | 查询点赞状态与本人点赞列表 |
| `POST /comment/listAll` | 公开 | 兼容旧列表（折叠评论默认遮蔽正文） |
| `POST /comment/listThreads`、`POST /comment/listReplies` | `SoftJWTAuth` | 主评论与子回复分页，附带点赞数与当前用户点赞态 |
| `POST /comment/reveal` | `SoftJWTAuth` | 按需展开被治理折叠的评论正文（作者删除后返回 404） |
| `POST /comment/publish`、`POST /comment/delete` | `JWTAuth` | 账号限流 10 次/分钟；支持 `@username` 提及通知 |
| `POST /comment/setLike` | `JWTAuth` | 账号限流 30 次/分钟；评论点赞/取消点赞 |
| `POST /social/follow`、`POST /social/unfollow` | `JWTAuth` | 账号限流 20 次/分钟；MQ 异步写入 |
| `POST /social/getAllFollowers`、`/getAllVloggers`、`/getCounts` | `JWTAuth` | 粉丝列表、关注列表与统计 |
| `POST /message/send`、`POST /message/list` | `JWTAuth` | 发送限流 30 次/分钟/账号；查询与指定联系人的最近消息 |
| `GET /notification/stream` | `JWTAuth` / SSE 鉴权 | 实时通知推送流（30 秒心跳） |
| `POST /notification/list`、`/markRead`、`/unreadCount` | `JWTAuth` / SSE 鉴权 | 通知列表、已读标记与未读数 |

### 6. 评论举报与审核

| 方法与路径 | 鉴权 | 说明 |
| --- | --- | --- |
| `POST /report/create`、`POST /report/get` | `JWTAuth` | 创建举报（账号限流 10 次/分钟，同事务写 Outbox）与查询本人举报结果 |
| `POST /moderation/list`、`POST /moderation/detail` | `JWTAuth` + 审核员表校验 | 分页查看工单列表、证据快照与决定时间线 |
| `POST /moderation/suggestions`、`POST /moderation/decide` | `JWTAuth` + 审核员表校验 | 揭示模型建议（记录独立复核状态）与提交维持/折叠/恢复/删除决定 |
| `POST /moderation/shadow-metrics`、`POST /moderation/calibration` | `JWTAuth` + 审核员表校验 | 查询模型耗时统计与独立复核校准数据 |
| `GET /moderation/stream` | `JWTAuth` + 审核员表校验 | 审核队列变更实时推送（跨实例经 Redis 广播） |

完整审核状态机与运行说明见 [评论审核文档](moderation/index.md)。

## 四、缓存、限流与消息队列

### Redis 核心用途

- **鉴权与会话缓存**：开发环境缓存 `account:<id>` 令牌与刷新映射，未命中时回源 MySQL 并回填；开启 HTTPS 安全会话后，以 MySQL 会话摘要为准。
- **Feed 与视频多级缓存**：最新流写入 ZSET `feed:global_timeline`；视频批量查询采用进程内短缓存 + Redis `video:entity:<id>` + MySQL 三级回源；视频详情 `video:detail:id=<id>` 与关注流回源使用互斥锁防击穿。
- **滑动窗口热榜**：互动热度按分钟写入 ZSET `hot:video:1m:<yyyyMMddHHmm>`，查询时通过 `ZUNIONSTORE` 聚合最近时间窗生成短期快照 `hot:video:merge:1m:<as_of>`，保证分页期间榜单不跳动。
- **接口限流**：基于 Redis 原子计数实现窗口限流。开发环境在 Redis 不可用时允许降级放行（`ratelimit.Limit`）；生产环境（`FEEDSYSTEM_PRODUCTION=true`）强制切换为 `ratelimit.LimitStrict`，Redis 异常时拒绝写请求并要求启动期 Redis、RabbitMQ 必须就绪。
- **审核广播**：审核工单状态变化后经 Redis Pub/Sub 通知各 API 实例向在线审核员推送刷新信号。

### RabbitMQ 拓扑与降级策略

| 交换机（Topic） | 消费者 | 职责与可靠性保障 |
| --- | --- | --- |
| `like.events` | `LikeWorker`、`NotificationWorker` | 异步更新点赞表与通知；发布失败时对失败目标降级直写 |
| `comment.events` | `CommentWorker`、`NotificationWorker` | 异步写入评论与通知；发布失败时降级直写 |
| `social.events` | `SocialWorker`、`NotificationWorker` | 异步写入关注关系与通知；发布失败时降级直写 |
| `video.popularity.events` | `PopularityWorker` | 更新 Redis 分钟窗热度；发布失败时直接更新 Redis |
| `video.timeline.events` | API 内 `TimelineConsumer` | 由 `OutboxPoller` 扫描 `outbox_msgs` 投递，写入 `feed:global_timeline` |
| 审核举报队列 | Worker 审核消费者 | 由 `moderation_outbox` 带 publisher confirm 投递，幂等建单，未解析消息进死信队列 |

业务队列统一配置死信交换机 `dlx.events`，失败消息按重试次数上限进入死信队列，避免单条异常消息阻塞正常消费。

## 五、核心功能 → 代码入口映射

| 领域 | 后端入口 | 前端入口 |
| --- | --- | --- |
| 进程装配与路由 | `backend/cmd/main.go`、`backend/internal/http/router.go`、`backend/internal/db/db.go` | `frontend/src/react/main.tsx`、`frontend/src/react/App.tsx` |
| 账号与安全会话 | `backend/internal/account/`、`backend/internal/auth/`、`backend/internal/middleware/jwt/` | `frontend/src/session/auth.ts`、`frontend/src/api/client.ts`、`frontend/src/react/AccountPages.tsx` |
| Feed 与共享播放器 | `backend/internal/feed/`、`backend/internal/video/service.go` | `frontend/src/react/VideoPages.tsx`、`frontend/src/api/feed.ts` |
| 本地分片与 OSS 直传 | `backend/internal/video/chunk_handler.go`、`backend/internal/upload/`、`backend/internal/video/asset_publish.go` | `frontend/src/react/UploadPage.tsx`、`frontend/src/react/directUpload.ts`、`frontend/src/react/ossTransport.ts` |
| 评论线程、点赞与折叠 | `backend/internal/video/comment_*.go` | `frontend/src/react/CommentPanel.tsx`、`frontend/src/react/FoldedComment.tsx` |
| 社交、私信与实时通知 | `backend/internal/social/`、`backend/internal/message/`、`backend/internal/worker/ssehub.go` | `frontend/src/react/SocialPages.tsx`、`frontend/src/react/NotificationButton.tsx`、`frontend/src/react/useNotificationStream.ts` |
| 评论审核与离线评测 | `backend/internal/moderation/`、`backend/cmd/worker/moderation.go`、`backend/cmd/moderation-eval/` | `frontend/src/react/ReportComment.tsx`、`frontend/src/react/ReportStatusPage.tsx`、`frontend/src/react/ModerationPage.tsx` |
| 生产编排与安全头 | `compose.production.yml`、`deploy/` | `frontend/Dockerfile`、`frontend/nginx*.conf`、`frontend/security-headers.conf` |
