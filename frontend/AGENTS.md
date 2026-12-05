# 前端开发约定

修改 `frontend/` 前，先遵守根目录 [AGENTS.md](../AGENTS.md) 中的通用红线与开发约定，并阅读 [frontend/README.md](README.md) 了解启动模式、页面路由与测试入口。

## 技术栈与兼容边界

- 固定使用 React 19、TypeScript、Vite 7、React Router 7、Zustand 5 与 CSS Modules。
- 保持后端 HTTP/SSE 协议兼容；传统开发模式沿用既有令牌存储键，启用 `VITE_SECURE_SESSIONS=true` 时仅在内存保存短期 access token 并通过同源 Cookie 恢复会话。
- 应用 API 客户端（`src/api/client.ts`）不得用于直接向阿里云 OSS 发送请求，避免泄露应用 Bearer 令牌；OSS 请求走独立的 `src/react/ossTransport.ts`。

## 设计与无障碍基准

- 品牌名称为 **GikGok**，颜色 Token 定义在 `src/react/tokens.css`：背景 `#0b0d12`、面板 `#151922`、主文字 `#f3f5f7`、次文字 `#a7afbe`、强调色 `#5eead4`、已赞色 `#fb7185`。
- 优先使用原生语义控件、Radix 弹层与标签页、Lucide 图标；交互目标最小 `44px`，保留清晰键盘焦点并尊重 `prefers-reduced-motion`。
- 界面改动需覆盖桌面与移动端视口（`360px`、`390px`、`768px`、`1440px`），验证键盘操作、失败状态与加载状态。
