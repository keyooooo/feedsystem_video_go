# OSS 直传与签名播放 API

本文档定义阿里云 OSS 浏览器直传、后端资产校验、作品发布绑定以及短期签名播放（OSS V4 / 阿里云 CDN A 类鉴权）的完整契约与配置要求。以下路径均包含 Nginx 和 Vite 提供给浏览器的 `/api` 前缀。

## 一、接口契约

| 方法与路径 | 请求体 | 成功响应 |
| --- | --- | --- |
| `POST /api/uploads` | `{"kind":"video","size":6291456,"content_type":"video/mp4"}` | `201`，返回 `upload` 与 `grant` |
| `POST /api/uploads/:id/credentials` | 空 | `200`，返回 `upload` 与续期后的 `grant` |
| `GET /api/uploads/:id` | 空 | `200`，返回 `upload` |
| `POST /api/uploads/:id/complete` | 空 | `200`，返回 `upload` |
| `POST /api/uploads/:id/cancel` | 空 | `200`，返回 `upload` |
| `POST /api/video/publish` | `{"title":"猫咪","description":"#猫咪","video_asset_id":"<id>","cover_asset_id":"<id>"}` | `200`，返回作品对象（沿用既有字段） |
| `POST /api/account/applyAvatar` | `{"asset_id":"<id>"}` | `200`，返回 `{"avatar_url":"/api/media/assets/<id>"}` |
| `GET` / `HEAD /api/media/assets/:id` | 空 | `307`，`Location` 为 15 分钟内有效的公网 HTTPS 播放地址，响应禁止缓存 |
| `GET /api/media/assets/:id?resolve=1` | 空 | `200`，返回 `{"url":"https://..."}`，复用相同的公开可见性校验与签名有效期，响应禁止缓存 |

上传会话、作品发布与头像应用接口使用既有应用 Bearer 令牌；`/api/media/assets/:id` 允许匿名访问已发布作品的媒体资产和当前生效的用户头像。前端分享链接始终使用站内作品详情页。

- **`upload` 字段**：包含 `id`、`kind`、`size`、`content_type`、`status`、`expires_at`（RFC 3339 UTC）。校验通过后，会话 ID 即作为资产 ID。
- **`grant` 字段**：包含 `bucket`、`region`（例如 `cn-guangzhou`）、`endpoint`（公网 HTTPS）、`key`、`access_key_id`、`access_key_secret`、`security_token`、`expires_at`。授权响应头强制携带 `Cache-Control: no-store`。

## 二、状态机与配额限制

- **会话生命周期**：`pending` 状态允许上传和续期，初始有效期 24 小时；每次 STS 签发有效期最长 15 分钟，剩余时间不足 15 分钟的会话不再签发新凭据；超时后查询返回 `expired`。
- **发布与幂等**：校验通过后进入 `ready`，保留至会话过期；绑定到作品或头像后变为 `published`。对 `ready` 或 `published` 会话重复调用 `/complete` 返回当前状态；重复取消已取消会话返回 `cancelled`；`cancelled`、`failed`、`expired` 均不可发布。
- **互斥与防复用**：发布与取消通过 MySQL 事务互斥校验。使用同一资产重复发布相同作品内容返回原记录；更改作品内容或尝试复用其他作品的已发布资产返回 `409`。
- **大小与频率上限**：
  - 视频仅接受 MP4，最大 200 MiB；封面与头像接受 JPEG、PNG、WebP，封面最大 10 MiB，头像最大 5 MiB。对象实际大小必须与声明大小一致。
  - 每个账号最多同时持有 12 个有效未发布会话，声明总大小不超过 512 MiB；每小时最多创建 30 个会话，每分钟最多请求 10 次凭据续期。
- **服务端安全边界**：后端生成 `direct-upload/staging/...` 临时 Key，STS 会话策略仅授权写入该精确对象（视频额外允许列举与中止分片）。完成校验时不采信客户端上传的 URL、ETag 或结果声明：后端先通过内网条件复制到客户端无权写入的 `direct-upload/assets/...` 最终 Key，再使用 `ffprobe` 与文件头检查实际大小和媒体格式。MySQL 保存对象 Key 与状态，作品和头像表只存稳定的站内 `/api/media/assets/<id>` 路径，历史本地文件继续走 `/static`。

## 三、业务错误码

业务错误统一返回 `{"code":"<错误码>","error":"可显示的信息"}`，并带 `Cache-Control: no-store`；应用 JWT 中间件沿用既有 401 响应格式。

| HTTP | `code` | 含义 |
| --- | --- | --- |
| 400 | `invalid_request` | JSON 格式、文件类型、大小或发布参数不合法 |
| 401 | 既有认证响应 | 登录令牌缺失、无效或已过期 |
| 404 | `not_found` | 会话不存在、属于其他账号，或媒体资产未公开 |
| 409 | `upload_conflict` | 会话状态冲突、资产已被占用，或 OSS 对象尚未上传完成 |
| 410 | `upload_expired` | 会话已过期或剩余有效期不足以签发凭据 |
| 422 | `invalid_media` | 实际文件大小或真实媒体格式校验未通过 |
| 429 | `upload_limit` | 超过未发布配额、创建频率或续期频率上限 |
| 503 | `upload_unavailable` | OSS/STS、数据库或限流服务暂不可用，可重试 |

## 四、服务端配置与 RAM 最小权限

OSS 直传默认关闭。后端设置 `OSS_DIRECT_UPLOAD=true` 启用，且要求 Redis 可用。核心环境变量如下：

| 环境变量 | 说明 |
| --- | --- |
| `OSS_REGION`、`OSS_BUCKET` | 私有 Bucket 所在地域（如 `cn-guangzhou`）与名称 |
| `OSS_UPLOAD_ROLE_ARN` | 供服务端 `AssumeRole` 的上传角色 ARN |
| `OSS_ACCESS_KEY_ID`、`OSS_ACCESS_KEY_SECRET` | 服务端 RAM 身份密钥（仅由后端持有，严禁放入前端构建参数） |
| `OSS_UPLOAD_ENDPOINT` | 绑定到该 Bucket 的公网 HTTPS 自定义域名（留空时回退默认公网 OSS 端点） |
| `OSS_PLAYBACK_ENDPOINT` | 可选，单独指定播放域名；留空时继承 `OSS_UPLOAD_ENDPOINT` |
| `OSS_FFPROBE_PATH` | 可选，默认 `ffprobe` |
| `CDN_AUTH_TYPE`、`CDN_AUTH_KEY` | 可选，启用阿里云 CDN A 类播放鉴权时填写（详见第六节） |

RAM 权限按最小范围配置，所有资源均限定到目标 Bucket：

- **服务端 RAM 用户**：允许 `sts:AssumeRole` 承担上传角色；对 `direct-upload/staging/*` 与 `direct-upload/assets/*` 允许 `oss:GetObject`；对 `direct-upload/assets/*` 允许 `oss:PutObject` 与 `oss:DeleteObject`。
- **上传 RAM 角色**：信任策略仅允许上述服务端 RAM 用户承担；权限仅允许对 `direct-upload/staging/*` 执行 `oss:PutObject`、`oss:ListParts` 和 `oss:AbortMultipartUpload`。后端签发 STS 时再通过会话策略收紧到单个精确 Key（图片凭据仅给 `oss:PutObject`）。

Bucket 须关闭公共访问且不开启版本控制。仅对 `direct-upload/staging/` 配置 2 天生命周期规则，自动清理过期对象和未完成分片，避免误删已发布资产。后端单进程最多并发校验 2 个对象，视频校验会经内网将已复制对象下载到临时目录（单文件最大 200 MiB），部署磁盘需保留相应余量。

## 五、React 前端接入、CORS 与 CSP

前端 `frontend/src/react/directUpload.ts` 负责会话管理、续期与断点记录，`ossTransport.ts` 通过阿里云 OSS SDK 签名并直连 OSS：视频按 5 MiB 分片、最多 3 并发、单分片最多重试 3 次，封面与头像使用独立图片上传会话。网络中断后，在同一浏览器登录同一账号并重选同一文件即可续传；取消上传会同步调用后端 `/cancel`。临时 STS 凭据仅保存在内存，应用 Bearer 令牌绝不发往 OSS。完成校验请求建议保持至少 100 秒超时，待状态变为 `ready` 或 `published` 后再发布。

| 前端构建参数 | 说明 |
| --- | --- |
| `VITE_OSS_DIRECT_UPLOAD` | 设为 `true`，须与后端 `OSS_DIRECT_UPLOAD` 成对开启 |
| `VITE_OSS_UPLOAD_ORIGIN` | 精确公网 HTTPS Origin（无尾斜杠），需与授权返回的上传地址匹配 |
| `VITE_OSS_PLAYBACK_ORIGIN` | 精确公网 HTTPS 播放 Origin，留空时继承上传 Origin；单独配置播放域名或 CDN 时须填写同一 Origin |

中国内地地域新开通的 OSS 使用公网数据 API 需绑定已备案的自定义 HTTPS 域名，且默认域名在浏览器直接播放时可能返回强制下载头。正式环境应绑定自定义域名并经真实浏览器验证播放与图片预览（参考 [阿里云 OSS 自定义域名](https://www.alibabacloud.com/help/en/oss/user-guide/access-buckets-via-custom-domain-names)）。

**OSS CORS 与 Nginx CSP 规则**：

- **CORS 来源**：仅填写实际访问页面的精确 Origin（例如 `https://demo.example.com`）；若临时经 SSH 隧道验收，可短期加入精确的回环来源并在验收后移除。
- **CORS 方法与头**：允许 `GET, HEAD, POST, PUT, DELETE`；允许请求头 `Content-Type, Range`；暴露响应头 `ETag, Accept-Ranges, Content-Range`；启用 `Vary: Origin`，预检缓存可设 600 秒（参考 [阿里云 OSS CORS](https://www.alibabacloud.com/help/en/oss/user-guide/configure-cross-origin-resource-sharing)）。
- **Nginx CSP**：前端镜像构建时自动生成安全头，`connect-src` 仅放行上传 Origin，`img-src` 与 `media-src` 仅放行播放 Origin，既有 `/static` 媒体继续同源读取。

## 六、阿里云 CDN A 类签名播放

生产环境如需通过阿里云 CDN 加速播放，在 API 环境注入 `CDN_AUTH_TYPE=A` 与 `CDN_AUTH_KEY`，并显式配置公网 HTTPS 的 `OSS_PLAYBACK_ENDPOINT`：

- API 会改用 CDN A 类 URL 鉴权替代 OSS V4 播放签名，但仍保留 `/api/media/assets/:id` 的公开状态校验，仅对已验证的最终资产 Key 的 `GET` / `HEAD` 请求签发。
- URL 中的时间戳为签发当刻的 Unix 秒数，程序不会额外叠加过期秒数，也不读取 `CDN_AUTH_TTL_SECONDS`；请在阿里云 CDN 控制台将鉴权 TTL 配置为 **900 秒**。
- 上传 STS 签发、服务端内网校验与孤立对象删除继续直连 OSS。切勿将 `CDN_AUTH_KEY` 写入前端构建参数；前端 `VITE_OSS_PLAYBACK_ORIGIN` 须与 CDN 域名一致，并在启用公开 HTTPS 入口前按安全会话要求重新构建前端镜像。

## 七、真实 Bucket 上线验收

CI 中的 Go 与 Playwright 测试对 OSS、STS 和签名过期做了本地模拟，上线前仍需使用专用测试 Bucket 和测试账号在真实云环境中完成以下验收：

1. 在浏览器上传超过 5 MiB 的 MP4 视频、封面与头像，确认文件字节直传 OSS 且未携带应用 Bearer 令牌。
2. 核对 OSS 预检请求、跨 Key 写入或读取被 STS 拒绝、断网续传、主动取消与后端校验状态流转。
3. 验证作品发布后稳定路径返回 `307`、媒体播放返回 `206 Content-Range`，并在等待签名实际过期后拖动进度条，确认能自动刷新地址并恢复播放位置。
4. 在桌面端与移动端 Safari 上分别核对视频拖动与画面比例表现。
