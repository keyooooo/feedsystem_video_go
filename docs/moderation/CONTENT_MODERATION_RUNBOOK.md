# 评论审核运行与演示手册

本手册说明评论举报与审核模块的本地启动、审核员授权、最短演示流程、阈值自动折叠验证以及离线与集成测试命令。业务规则与运行模式定义见 [设计规格](CONTENT_MODERATION_SPEC.md)。

## 一、环境变量与启动

### 1. 审核相关环境变量

| 环境变量 | 适用进程 | 说明 |
| --- | --- | --- |
| `MODERATION_MODEL` | Worker / `moderation-eval` | 启用模型评估时填写模型标识（例如 `deepseek-v4-1-flash-economy-261017`）；留空时不启动模型循环，工单可由审核员手动审理 |
| `MODERATION_MODEL_BASE_URL` | Worker / `moderation-eval` | OpenAI 兼容接口地址，例如火山方舟 `https://ark.cn-beijing.volces.com/api/v3` |
| `MODERATION_API_KEY` | Worker / `moderation-eval` | 模型服务 API Key（未设时回退读取 `DASHSCOPE_API_KEY`）；严禁写入仓库文件 |
| `MODERATION_AUTO_FOLD_MODE` | Worker | `approved`（默认，需放量与校准门槛）、`threshold`（置信度 ≥ `0.90` 自动折叠演示）、`shadow`（仅记录建议） |

### 2. 使用 Docker Compose 启动

从仓库根目录的终端临时注入环境变量并启动，Key 仅留在当前终端与目标容器环境中：

```bash
export MODERATION_MODEL='deepseek-v4-1-flash-economy-261017'
export MODERATION_MODEL_BASE_URL='https://ark.cn-beijing.volces.com/api/v3'
export MODERATION_AUTO_FOLD_MODE='shadow'   # 演示自动折叠时改为 threshold
read -rsp '请输入模型 API Key: ' MODERATION_API_KEY
printf '\n'
export MODERATION_API_KEY

docker compose up -d --build --wait
docker compose logs --tail=100 backend worker
```

API 启动时会自动迁移全部审核表与评论治理字段。若后续修改了 `MODERATION_AUTO_FOLD_MODE` 或模型配置，需重新创建 `worker` 容器使其生效。启用 `threshold` 模式后，Worker 启动日志会打印 `Moderation execution mode: threshold; fold confidence threshold: 0.90`。

### 3. 本机源码运行

先用 `docker compose up -d --wait mysql redis rabbitmq` 拉起中间件，再按根目录 [README.md](../../README.md#本地源码开发) 分别启动 API、Worker 与前端。注意模型环境变量需设置在启动 Worker 的终端里。

## 二、授权审核员账号

先在网页注册一个独立演示账号，从 `accounts` 表查出其 `id`，再将该 ID 写入 `moderation_reviewers`（把下方 `123` 替换为实际 ID）：

```sql
INSERT INTO moderation_reviewers (account_id) VALUES (123)
ON DUPLICATE KEY UPDATE account_id = VALUES(account_id);

-- 检查放量表状态（新建开发库默认为空）
SELECT policy_id, percent FROM moderation_rollouts;
```

若开发库已有历史放量记录且只需运行影子模式，先将其归零：

```sql
UPDATE moderation_rollouts SET percent = 0;
```

## 三、最短端到端演示

1. 用作者账号发布视频，并发表两条评论：一条明确营销评论，一条引用上文劝阻广告的回复。
2. 用举报者账号在评论菜单中选择“举报”，提交原因并记录返回的举报编号。
3. 观察 Worker 日志与 `/moderation` 审核台，确认工单进入队列（即使模型不可用或超时，工单也会进入待人工队列）。
4. 审核员先阅读目标正文与回复语境，按需点击查看模型建议，选择处置方式（维持 / 折叠 / 恢复 / 删除）、条款与理由并保存；保存后可点击“审核下一条”连续处理。
5. 折叠营销评论后刷新视频页，确认评论区默认仅在底部展示“已折叠评论”入口，点击后才展开并请求正文；恢复后正文重新正常展示；删除后正文清空且不可展开。
6. 切回举报者账号，通过站内通知或 `/reports/<举报编号>` 核对处理结果，并确认普通账号访问 `/moderation` 会被拒绝。

### 阈值自动折叠验证（`threshold` 模式）

启动 Worker 前设置 `MODERATION_AUTO_FOLD_MODE=threshold` 并重建 Worker。发表明确营销评论并举报后，可核对以下状态：

- 工单进入 `resolved`，对应运行记录满足 `execution_mode = threshold`、`execution_outcome = applied`。
- 评论标记为 `moderation_folded = true`，决定记录中 `reviewer_id = 0`，评论区仅在底部收起展示。
- 置信度低于 `0.90`、证据缺失、引用劝阻或工具协议校验失败的工单自动转入人工队列，不会被自动折叠或删除。

## 四、本地测试与隔离集成回归

### 1. 日常离线回归（零模型额度消耗）

```bash
cd backend
go test -count=1 ./internal/moderation
go run ./cmd/moderation-eval -scripted -input internal/moderation/testdata/eval-smoke.jsonl
```

### 2. 真实中间件端到端测试

该测试会写入隔离测试库与专用 RabbitMQ vhost，请务必使用可丢弃的 `moderation_e2e_test` 环境（服务定义见 [moderation-e2e.yml](../../.github/workflows/moderation-e2e.yml)）：

```bash
cd backend
export MODERATION_TEST_MYSQL_DSN='moderation:test-password@tcp(127.0.0.1:3306)/moderation_e2e_test?parseTime=true'
export MODERATION_TEST_AMQP_URL='amqp://moderation:test-password@127.0.0.1:5672/moderation_e2e_test'
export MODERATION_TEST_REDIS_ADDR='127.0.0.1:6379'
go test -race -tags=moderation_e2e -count=1 -timeout=90s -v ./internal/moderation
```

如需在隔离测试中针对单条合成营销工单验证真实模型调用终结工具，在配置好上述中间件与模型环境变量后，显式附加 `MODERATION_E2E_REAL_FOLD=1` 仅跑 `TestReportEndToEnd`：

```bash
MODERATION_E2E_REAL_FOLD=1 go test -tags=moderation_e2e -run '^TestReportEndToEnd$' -count=1 -timeout=90s -v ./internal/moderation
```

### 3. 前端审核界面回归

```bash
cd frontend
npm run lint && npm run typecheck
npx vitest run src/react/FoldedComments.test.tsx src/react/ReportComment.test.tsx
npx playwright test e2e/moderation.spec.ts --project=chromium --workers=1
```

## 五、常见问题排查

- **举报后审核台看不到工单**：依次检查 `moderation_reports`、`moderation_outbox`（`published_at` 是否已填充）、RabbitMQ 连接以及 Worker 日志。
- **工单进入待审但没有模型建议**：检查 Worker 是否设置了 `MODERATION_MODEL` 与 `MODERATION_API_KEY`，并查看 `moderation_shadow_runs` 中记录的失败原因与证据状态。
- **保存决定返回 `409`**：说明工单或评论治理版本已变更（如另一审核员刚改判或作者删除了评论），刷新工单详情后再操作。
- **SSE 断线**：客户端会自动重连并重新拉取队列，也可手动点击刷新按钮补齐状态。
