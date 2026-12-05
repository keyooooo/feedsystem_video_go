# 生产部署与回滚手册

本文档说明 `feedsystem_video_go` 的生产镜像构建、环境配置、本地回环预发布、数据迁移恢复、公开 HTTPS 入口部署及回滚步骤。所有生产构建都必须在干净的 Git 工作树上执行，并记录经过测试的 40 位提交 SHA 与镜像 ID。

## 一、构建固定版本镜像

服务器需安装支持 `!override` 语法的 Docker Compose。使用仓库脚本一次性构建 MySQL 8.4 LTS、API、Worker 和 React 四个镜像（用归档分发源码时保留文件权限，确保 RabbitMQ 容器能读取挂载配置）：

```bash
git rev-parse HEAD

# 启用 OSS 直传与 HTTPS Cookie 安全会话（公开上线推荐）
RELEASE_SECURE_SESSIONS=true deploy/build-images.sh true https://media.example.com https://media.example.com

# 仅做基础回环冒烟（关闭 OSS 直传，沿用传统令牌协议）
deploy/build-images.sh false
```

脚本会检查工作树是否干净，并在输出中打印 `MYSQL_IMAGE`、`API_IMAGE`、`WORKER_IMAGE`、`FRONTEND_IMAGE` 及其完整镜像 ID：

- 启用安全会话时，前端镜像标签自动带 `-cookie` 后缀，需与公开 HTTPS Compose 配置成对使用。
- MySQL 镜像由 `deploy/mysql.Dockerfile` 基于固定摘要的官方 8.4 LTS 镜像构建；Redis 7.4 与 RabbitMQ 4.4 请拉取经同轮验证的固定镜像，并用 `docker image inspect` 记录 digest 后写入环境文件。
- 若目标服务器内存或磁盘紧张，可在独立构建机执行 `docker save` 并校对 SHA-256，再传至目标机 `docker load` 导入。

## 二、准备生产环境文件与密钥

将 [deploy/.env.production.example](../deploy/.env.production.example) 复制到源码目录之外（例如 `~/.config/feedsystem/release.env`），把目录权限设为 `700`，文件权限设为 `600`：

1. 使用 `openssl rand -hex 32` 分别为 `MYSQL_ROOT_PASSWORD`、`MYSQL_PASSWORD`、`REDIS_PASSWORD`、`RABBITMQ_PASS` 和 `JWT_SECRET` 生成五个互不相同的强密钥。业务容器使用独立的 `feedsystem_app` 数据库用户。
2. 填入上一步输出的四个应用镜像名，以及固定版本的 `REDIS_IMAGE` 和 `RABBITMQ_IMAGE`。
3. 参照 [OSS 直传与签名播放 API](api/oss-upload.md) 配置私有 Bucket、服务端 RAM 用户、上传角色 ARN、staging 生命周期、CORS 来源以及可选的阿里云 CDN A 类签名参数。RAM 密钥与 CDN 密钥仅由 API 容器读取，严禁放入前端镜像。
4. 如需启用评论审核模型，补充 `MODERATION_MODEL`、`MODERATION_MODEL_BASE_URL`、`MODERATION_API_KEY` 与 `MODERATION_AUTO_FOLD_MODE`（详见 [评论审核运行手册](moderation/CONTENT_MODERATION_RUNBOOK.md)）。
5. 每次升级保留上一版镜像与环境文件副本，便于快速回滚。

## 三、回环预发布与数据迁移

[compose.production.yml](../compose.production.yml) 默认仅在 `127.0.0.1:15174` 暴露前端入口，不对外开放端口。使用独立项目名启动预发布栈，避免覆盖现有数据卷；若自定义子网，确保 `FRONTEND_PROXY_IP` 位于子网内且落在动态地址池之外：

```bash
preview=(docker compose --env-file "$HOME/.config/feedsystem/release.env" \
  -p feedsystem-preview -f compose.production.yml)
"${preview[@]}" config --quiet
"${preview[@]}" up -d --wait mysql redis rabbitmq
```

若需要从旧库迁移数据，**在 API 首次启动前**将经 SHA-256 校验过的逻辑快照与历史本地上传目录导入新项目的空卷（从 MySQL 8.0 迁移到 8.4 LTS 时，务必在全新 8.4 数据卷中恢复逻辑 SQL，不要直接挂载旧版 8.0 物理数据目录）：

```bash
backup="/path/to/verified-backup-dir"
sha256sum -c "$backup/SHA256SUMS"

gzip -dc "$backup/feedsystem_video_go.sql.gz" | "${preview[@]}" exec -T mysql \
  sh -ec 'export MYSQL_PWD="$MYSQL_ROOT_PASSWORD"; exec mysql -uroot "$MYSQL_DATABASE"'

gzip -dc "$backup/feedsystem_video_go.uploads.tar.gz" | "${preview[@]}" run -T --rm \
  --no-deps --user 0 --entrypoint sh backend \
  -ec 'tar -C /app/.run/uploads -xf - && chown -R app:app /app/.run/uploads'

# 仅在恢复后的副本中清空旧刷新令牌，配合新 JWT_SECRET 验证旧会话失效
printf "UPDATE accounts SET refresh_token = '';\n" | "${preview[@]}" exec -T mysql \
  sh -ec 'export MYSQL_PWD="$MYSQL_ROOT_PASSWORD"; exec mysql -uroot "$MYSQL_DATABASE"'

"${preview[@]}" up -d --wait
"${preview[@]}" ps
```

Worker 依赖 API 健康检查通过（完成迁移且依赖就绪）后自动启动。数据库恢复后，顺带核对 `outbox_msgs` 与 `moderation_outbox` 中的待投递记录。通过 SSH 本地端口转发访问预发布站点：

```bash
ssh -N -L 15174:127.0.0.1:15174 <user>@<server-host>
```

在 `http://127.0.0.1:15174` 逐项验证 `/api/readyz`、首页与深层路由刷新、注册登录、旧媒体 `206 Content-Range` 拖动播放、私信与互动通知，并确认预发布容器未监听公网端口、内存与磁盘余量充足。

## 四、公开 HTTPS 入口上线

在域名、证书与下方全部检查项就绪后，叠加 [deploy/compose.public.yml](../deploy/compose.public.yml) 启动正式项目：

```bash
docker compose --env-file "$HOME/.config/feedsystem/release.env" \
  -p feedsystem-prod -f compose.production.yml -f deploy/compose.public.yml up -d --wait
```

公开覆盖配置会自动完成以下保护：

- 前端 Nginx 监听 80/443（80 跳转 HTTPS，443 终止 TLS 并下发 HSTS），挂载 `${TLS_DIR:-/etc/letsencrypt}` 证书目录，健康检查改走内部 `127.0.0.1:8081/readyz`。证书续期后在容器内执行 `nginx -t` 并平滑重载。
- 后端根据 `FEEDSYSTEM_PUBLIC_HOST` 自动开启 `SESSION_COOKIE_ORIGIN=https://<域名>`，并仅信任 Compose 内部固定 IP 的前端 Nginx 作为代理（覆盖客户端转发头）。

公开切流前必须全部确认以下阻断项：

| 检查项 | 验收要点 |
| --- | --- |
| 入口与网络边界 | 域名解析、证书链、HTTP 跳转、HSTS、Host 校验、深层路由、Range 播放及防火墙策略；确认无遗留直连 8080 的调用方后关闭公网 8080 端口 |
| 安全会话 | 确认前后端均启用安全会话，实测 Cookie 属性、CSRF 拒绝、令牌刷新轮换、改密/登出撤销、账号切换与服务重启 |
| OSS 与播放 | 在真实 Bucket 验证私有权限、服务端内网校验、断网续传、取消、CORS 精确来源、签名过期续播以及移动端 Safari 表现 |
| 密钥与监控 | 确认旧密钥与旧会话已失效，记录本次部署的提交 SHA 与镜像 ID；核对依赖漏洞扫描、备份恢复演练以及磁盘、内存、`/readyz`、队列积压、5xx 与 OSS 用量告警 |

## 五、回滚流程

1. **无破坏性表结构变更时**：切回上一版已验收的镜像标签与对应环境文件，成对恢复 API、Worker 与 React 容器并重新执行 `up -d --wait`。若会话协议发生切换，已登录用户需要重新登录。
2. **存在不兼容数据库变更时**：先暂停写入并导出当前库与新增上传文件，在独立 Compose 项目中恢复至兼容版本的数据卷，验证登录、视频播放、Range 与端口暴露后再切换公网入口。
3. 回滚完成后，务必再次检查 `/api/readyz`、主流程播放与对外监听端口，并保留异常现场日志与快照供复盘。
