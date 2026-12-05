# GikGok React 前端开发指南

`frontend/` 是 `feedsystem_video_go` 的 Web 前端工程（品牌名 **GikGok**），基于 React 19 + TypeScript + Vite 7 + React Router 7 + Zustand 5 + CSS Modules 构建。界面采用暗色主题（炭黑背景、青绿强调与珊瑚红点赞态），适配桌面侧栏、平板和手机视口。

开始修改前，请先阅读根目录 [AGENTS.md](../AGENTS.md) 与前端局部约定 [AGENTS.md](AGENTS.md)。

## 一、启动模式

需要 Node.js 24（版本见 `.nvmrc`）。在 `frontend/` 目录下安装依赖后，按需选择以下三种启动方式：

### 1. 纯界面预览（内置片源 + 本地 Mock）

```bash
npm ci
npm run dev
```

使用仓库内置的竖屏、方形和横屏片源与同源模拟接口，不依赖后端服务，适合快速调试页面布局与交互。

### 2. 连接本地 Go API

先按根目录 [README.md](../README.md#本地源码开发) 启动中间件、API 和 Worker，再以 `test` 模式启动 Vite，将 `/api` 与 `/static` 代理到后端：

```bash
API_PROXY_TARGET=http://127.0.0.1:8080 npm exec vite -- --mode test --port 5173 --strictPort
```

若上游是已在 `/api` 下暴露接口的预发布网关，保留路径后缀即可，例如 `API_PROXY_TARGET=http://127.0.0.1:15174/api`；`/static` 会自动代理到上游根路径。

### 3. 真实 OSS 直传联调

需要验收真实阿里云 OSS 上传或签名播放时，配置 `API_PROXY_TARGET` 及对应的 `VITE_OSS_*` 环境变量后运行：

```bash
npm run dev:oss
```

默认监听独立端口 `5174`。具体构建与 CORS/CSP 变量见 [OSS 直传 API](../docs/api/oss-upload.md#五react-前端接入cors-与-csp)。

## 二、页面路由与核心模块

| 路由 | 权限 | 说明 |
| --- | --- | --- |
| `/`、`/?feed=hot`、`/?feed=following` | 推荐与热榜公开，关注需登录 | 首页沉浸式 Feed 流（支持已加载列表搜索、视频窗口化挂载、自动播放与下一个视频预加载）；`/feed` 自动重定向到 `/` |
| `/hot` | 公开 | 热度榜单列表视图 |
| `/video/:id` | 公开 | 视频详情页，与首页共用播放器展示组件，支持宽屏右侧评论栏与窄屏弹层 |
| `/video` | 登录 | 视频与封面上传、分片续传/OSS 直传与发布（上传途中离页有二次确认） |
| `/account` | 公开 / 登录 | 未登录进入登录页；已登录展示本人主页（「作品」与「喜欢」标签） |
| `/account/register`、`/account/change-password` | 公开 | 注册与修改密码 |
| `/u/:id` | 公开 | 作者公开主页、资料统计、作品网格、粉丝与关注列表 |
| `/messages`、`/messages/:peerId` | 登录 | 联系人列表与私信会话 |
| `/settings` | 登录 | 资料编辑、头像更换与退出登录 |
| `/reports/:id` | 登录 | 举报者查看本人举报工单的处理进度与公开结果 |
| `/moderation` | 登录（审核员） | 评论审核台：待审队列、脱敏证据查看、人工处置、分批审核与 SSE 实时刷新 |

请求封装（`src/api/client.ts`）和会话存储（`src/session/auth.ts`）合并并发 401 刷新请求，并阻止退出后的迟到响应恢复登录；启用 `VITE_SECURE_SESSIONS=true` 时仅在内存保存短期 access token（详见 [HTTPS Cookie 安全会话](../docs/api/session.md)）。

## 三、检查与测试

按修改范围分层运行验证，避免编码过程中反复执行重型浏览器套：

```bash
# 快速反馈（秒级）
npm run lint
npm run typecheck
npm test                          # 全部 Vitest 单元/组件测试
npx vitest run src/utils/jwt.test.ts  # 指定单文件快测

# 完整浏览器回归与生产构建（收尾或合并前运行）
npx playwright install --with-deps chromium webkit
npm run test:e2e
npm run build
npm run verify                    # 依次运行 lint、typecheck、单测、build 和 E2E
```

- **依赖安全扫描**：`npm audit --audit-level=high`。
- **生产 Nginx 容器冒烟**：安装 Chromium 与 WebKit 后，在仓库根目录运行 `bash frontend/scripts/container-smoke.sh`，验证生产镜像的深层路由、安全响应头、CSP、缓存策略与媒体 Range。
- **真实服务器联调（按需显式执行）**：`npm run test:live` 使用专用测试账号（凭据存放在被忽略的 `.e2e-accounts.local`，权限 `600`）与合成素材；只读浏览器播放验证使用 `LIVE_VIDEO_ID=<作品ID> npm run test:live:browser`。

## 四、镜像构建

`npm run build` 输出静态产物到 `frontend/dist/`。从仓库根目录构建生产 Nginx 镜像：

```bash
docker build -f frontend/Dockerfile -t feedsystem-frontend .
```

正式发布建议使用 [deploy/build-images.sh](../deploy/build-images.sh) 统一注入提交 SHA、安全会话与 OSS Origin 构建参数；完整上线流程见 [生产部署与回滚手册](../docs/deploy.md)。
