# HTTPS Cookie 安全会话

公开 HTTPS 部署支持将登录刷新凭据迁入 HttpOnly Cookie，避免长期令牌暴露给浏览器脚本。开发环境未配置该开关时，继续沿用既有的 JWT + 刷新令牌协议。

## 一、启用方式

前后端必须成对启用：

- **后端**：在 API 环境设置精确的站点 HTTPS 来源，例如 `SESSION_COOKIE_ORIGIN=https://demo.example.com`（由 `deploy/compose.public.yml` 根据 `FEEDSYSTEM_PUBLIC_HOST` 自动生成）。
- **前端**：构建 React 镜像时设置 `VITE_SECURE_SESSIONS=true`（使用 `RELEASE_SECURE_SESSIONS=true deploy/build-images.sh ...` 自动生成带 `-cookie` 后缀的镜像）。

生产入口必须使用有效 TLS 证书与同源 HTTPS。具体部署步骤见 [生产部署与回滚手册](../deploy.md)。

## 二、接口契约

| 方法与路径 | 请求要求 | 成功响应 |
| --- | --- | --- |
| `POST /api/account/login` | 用户名与密码 JSON，携带精确匹配的站点 `Origin` | `200`，返回短期 access token 与账号信息，同时下发刷新 Cookie |
| `POST /api/account/refresh` | 同源请求 + 刷新 Cookie | `200`，轮换刷新 Cookie 并签发新的 access token |
| `POST /api/account/logout` | 同源请求 + 刷新 Cookie（允许在 access token 过期后调用） | `200`，撤销数据库会话并清除 Cookie |
| `POST /api/account/changePassword` | 同源请求 + 改密 JSON | `200`，撤销该账号当前活跃会话 |

## 三、Cookie 属性与服务端约束

- **Cookie 安全属性**：使用 `__Host-` 前缀，设置 `Secure`、`HttpOnly`、`SameSite=Strict`，且不设置 `Domain`。所有签发或轮换凭据的响应均禁止缓存。
- **错误状态码**：来源校验失败返回 `403`，缺失或过期的会话返回 `401`，底层存储不可用返回 `503`。
- **MySQL 单活跃会话**：数据库仅保存 access token 与刷新凭据的 SHA-256 摘要，不存明文。access token 最长有效 15 分钟；刷新会话最长 7 天且采用固定截止时间。每个账号保持单一活跃会话：刷新操作在 MySQL 事务中锁定账户行，旧 Cookie 的延迟拒绝响应不会覆盖已轮换的新 Cookie；重新登录、改密或退出后，既有令牌立即失效。
- **实时流鉴权**：开启安全会话后，`/api/notification/stream` 同样使用短期应用 Bearer 令牌并随会话状态复查。

## 四、前端会话行为

- React 仅在内存中保存短期 access token，页面刷新时通过同源刷新 Cookie 恢复登录态，不再把长期令牌写入 `localStorage`（启用安全会话时会自动清理遗留的 `localStorage` 凭据）。
- 支持 Web Locks API 的浏览器会将多标签页的 Cookie 刷新请求串行化，防止并发轮换导致会话互踢。
- 显式退出仅记录本地退出状态；若退出接口暂时不可用，前端会阻止本机自动恢复登录，服务端彻底撤销仍需退出请求成功返回。切换账号时递增会话版本，立即中止归属旧账号的 OSS 上传流程。
