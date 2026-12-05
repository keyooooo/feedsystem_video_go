# 评论举报与内容治理 Agent · 设计规格

本规格定义 `feedsystem_video_go` 评论举报与治理闭环的业务边界、系统架构、运行模式、Agent 决策契约与离线评测门槛。实操启动与测试命令见 [运行与演示手册](CONTENT_MODERATION_RUNBOOK.md)，历史阶段计划与验收记录归档于 [自动决策开发计划](../archive/moderation-automation-plan.md) 和 [影子版验收记录](../archive/moderation-shadow-acceptance-2026-11-24.md)。

## 一、业务边界与用户体验

登录用户可举报任意已发表的主评论或子回复，立即获得举报编号，并在站内通知与 `/reports/:id` 查看处理进度与公开结果。

审核员在 `/moderation` 查看被举报原文、回复语境、Agent 引用的脱敏证据和适用条款，可执行维持展示（`keep`）、折叠（`fold`）、恢复展示（`restore`）或删除评论（`delete`）。被折叠的评论统一归入评论区底部的“已折叠评论”入口：默认不渲染头像、作者、正文与操作，读者点击入口后再展开并按需请求正文。作者已删除或审核员已删除的正文始终不可展开；删除主评论时整个线程从公开列表移除，数据库保留审计记录。

例如，评论“别信楼上说的‘加群领返现’，那是骗人的”被举报为广告时，Agent 会调取父评论区分招揽与引用劝阻，并在审核台标出两段引文来源；若父评论已被删除，系统记录证据缺失并转人工。

视频标题与简介仅作为文本语境。视频画面、音轨、私信、账号封禁和视频下架不在当前自动化范围内；举报原因选择 `media_only`（视频画面或音频）时，建单后直接进入人工队列。

## 二、技术选型与代码接入点

| 职责 | 当前实现 | 说明 |
| --- | --- | --- |
| 举报、工单与审核动作 | Gin、GORM、MySQL | 同事务校验评论版本、更新治理状态、写入决定与结果通知，工单与证据跨重启保留 |
| 异步编排 | RabbitMQ、事务 Outbox、`backend/cmd/worker` | 独立于 API 进程，使用审核专用队列与连接，慢模型调用不阻塞点赞或评论消费者 |
| 并发取证 | Go Repository、`errgroup` | 基础取证为固定只读查询，由 Go 并发拉取并裁剪脱敏；额外语境由模型按需补证 |
| Agent 与模型 | CloudWeGo Eino（`compose.Graph` + `ToolsNode`） | 带回边的图表达补证循环并限制轮数；支持火山方舟 OpenAI 兼容模型（默认示例 `deepseek-v4-1-flash-economy-261017`）与脚本化模型桩 |
| 限流与实时刷新 | Redis、React/TypeScript、SSE | Redis 限流账号举报并跨实例广播工单变更；SSE 唤醒审核台刷新队列 |

代码接入点：

- 审核域拥有独立的 Outbox 表与投递器，不与 [视频时间线 Outbox](../../backend/internal/worker/outboxworker.go) 混用；评论举报入口绑定从评论列表取得的真实评论 ID（见 [评论处理器](../../backend/internal/video/comment_handler.go)）。
- 审核实时流单独校验审核员成员表并通过 Redis 广播跨实例事件，长连接鉴权与 Nginx 无缓冲配置分别见 [通知 Hub](../../backend/internal/worker/ssehub.go)、[JWT 中间件](../../backend/internal/middleware/jwt/jwt.go)、[前端通知重连](../../frontend/src/react/useNotificationStream.ts) 与 [Nginx 路由配置](../../frontend/nginx-routes.conf)。

## 三、受理、建单与崩溃恢复

1. **事务受理**：`POST /report/create` 校验登录态、理由枚举（`spam_promo` / `harassment` / `media_only` / `other`）与评论可见性；客户端携带 `request_id`，API 在同一 MySQL 事务中写入举报记录与 `moderation_outbox` 并返回 `202 + report_id`。同账号同键同参数幂等返回原编号，换参数返回 `409`。
2. **确认投递与幂等建单**：Worker 投递器发送持久消息到持久队列，收到 RabbitMQ publisher confirm 且无 mandatory return 后才标记已发。建单消费者按 `report_id` 唯一约束幂等插入 `queued` 工单，提交后 ACK；无法解析的消息进入死信队列，对账任务扫描长期未建单记录并补发。
3. **数据库租约与容错**：Worker 执行循环领取 `queued` 工单时写入限时租约与执行版本，释放事务后再取证和调用模型。进程异常退出后，超时租约可被其他 Worker 重新领取，旧执行者提交时会被版本校验拦截。可重试短暂故障采用退避重试（最多 3 次），耗尽后转人工并记录失败原因。

| 状态流转 | 触发条件 |
| --- | --- |
| `queued → running` | Worker 成功领取租约；多 Worker 竞争时仅一个执行版本可提交 |
| `running → awaiting_review` | 影子模式建议、未通过自动折叠门槛、模型不可用、超时或证据不足 |
| `running → resolved` | 满足自动折叠条件并事务提交成功，或核实目标已被作者删除（`target_removed`） |
| `awaiting_review → resolved` | 审核员提交维持、折叠或删除；已结案工单支持按最新版本人工改判并追加审计记录 |

## 四、并发取证与 Eino Agent 决策协议

Worker 先读取目标评论正文、作者 ID、视频 ID、根评论及回复目标 ID 与治理状态，再以这些服务端 ID 为边界，并发拉取视频标题/简介、作者公开资料、同线程最小上下文及该对象的历史已终审摘要。每个来源记录 `status = ok | empty | unavailable`、取证时间、证据 ID 与脱敏文本；发往模型的账号名与联系方式均做工单内脱敏处理，日志不打印敏感正文。

```text
基础证据 → Eino ChatModel
             ├─ 只读补证工具 → Go 校验作用域与预算 → ToolsNode → 回传 ChatModel
             ├─ 终结工具 submit_review_decision → Go 校验参数与引用 → 结束图并交 Worker 事务执行
             └─ 超时、无效输出或预算耗尽 → 保存诊断并转人工
```

Agent 绑定两个只读工具与一个终结决策工具（协议版本 `decision-tool-v1`）：

- `get_thread_context(scope, limit)`：仅允许拉取当前评论的父链或同线程邻近评论（最多 5 条），服务端禁止指定跨线程 ID。
- `get_policy_clause(policy_id)`：返回当前工单固定政策版本（`comment-v1`，含 `SPAM_PROMO`、`HARASSMENT`）的条款与例外说明。
- `submit_review_decision`：提交最终决策意图，当前仅允许动作 `fold`（限定 `SPAM_PROMO`）或 `needs_review`，绝不赋予 Agent 删除权限。工单 ID、评论 ID、租约与执行版本均由 Worker 上下文绑定，模型传入的未知字段或越权参数直接拒绝。

```json
{
  "action": "fold",
  "policy_id": "SPAM_PROMO",
  "confidence": 0.96,
  "evidence_ids": ["target:1", "parent:1"],
  "reason": "目标评论主动招揽返现并提供站外导流渠道。"
}
```

每次执行默认限制最多 3 次模型请求、4 次只读工具调用、1 次终结调用与 20 秒总时限。若单次响应混合只读与终结调用或包含多个终结调用，整批拒绝并转人工。所有违规建议都必须引用本次有效快照中的目标证据（`target:1`）。

## 五、运行模式与并发裁决

自动折叠行为由部署环境变量 `MODERATION_AUTO_FOLD_MODE` 控制，不接受模型或请求参数覆盖，且仅对新领取的工单生效（执行模式记录在每次运行的 `execution_mode` 字段）：

| 模式 | 行为边界 |
| --- | --- |
| `approved`（默认） | 最严格模式：除有效终结意图、证据完整与置信度 ≥ `0.90` 外，还需通过 Go 保守规则（`spam-promo-v3`，校验主动招揽、促销词、导流渠道且排除引用劝阻反例），并匹配 `moderation_rollouts` 放量记录与至少 30 条无拒绝的独立人工复核记录。 |
| `threshold` | 演示与评估模式：有效的 `SPAM_PROMO` 终结折叠意图置信度 ≥ `0.90` 且目标及必要父评论证据有效时，Worker 在事务中自动折叠；不要求固定关键词匹配、放量记录或人工校准样本。 |
| `shadow` | 纯影子模式：仅保存模型建议与拟采取动作，不执行任何自动折叠，全部可审工单进入人工队列。 |

三种模式共享同一套 MySQL 事务并发裁决：提交前锁定目标评论行，重新校验执行租约、工单版本、评论治理版本、正文摘要与删除状态。人工已维持或恢复过的同一正文，后续自动建议一律转人工；审核员提交过期版本返回 `409`；已生效的相同动作复用既有决定并去重通知。

## 六、数据表与核心接口

- **持久化表（共 8 张）**：`moderation_reports`（唯一键 `(reporter_id, request_id)`）、`moderation_outbox`（`report_id` 唯一）、`moderation_cases`（状态、版本、租约与重试调度）、`moderation_reviewers`（审核员白名单）、`moderation_suggestion_views`（记录审核员何时主动查看模型建议，用于区分独立复核）、`moderation_decisions`（决定与改判审计）、`moderation_shadow_runs`（证据快照、协议/规则版本、执行模式与耗时）和 `moderation_rollouts`（按评论 ID 固定分桶的放量开关）。
- **核心接口**（浏览器经 `/api` 前缀调用，完整路由亦汇总在 [系统架构文档](../architecture.md#6-评论举报与审核)）：
  - 举报与展开：`POST /report/create`、`POST /report/get`、`POST /comment/reveal`
  - 审核台：`POST /moderation/list`、`POST /moderation/detail`、`POST /moderation/suggestions`、`POST /moderation/decide`、`POST /moderation/shadow-metrics`、`POST /moderation/calibration`、`GET /moderation/stream`

## 七、离线评测与正式放量门槛

`backend/cmd/moderation-eval` 复用生产的 Eino 图与 Go 规则，支持断网脚本化冒烟、标注表导出导入、开发/留出集线程去重校验以及放量配置生成：

```bash
cd backend
# 脚本化流程冒烟（不消耗模型额度）
go run ./cmd/moderation-eval -scripted -input internal/moderation/testdata/eval-smoke.jsonl

# 校验开发草案数据摘要与线程唯一性
go run ./cmd/moderation-eval -validate-only -input internal/moderation/testdata/eval-dev-draft.jsonl

# 导出隐藏草案标签的审核表并合并人工复核结果
go run ./cmd/moderation-eval -export-label-sheet -input internal/moderation/testdata/eval-dev-draft.jsonl > label-sheet.json
go run ./cmd/moderation-eval -import-label-sheet reviewed-sheet.json -input internal/moderation/testdata/eval-dev-draft.jsonl -reviewed-version comment-dev-reviewed-v1 > reviewed.jsonl

# 校验留出集离线门槛并生成默认 percent=0 的放量配置
go run ./cmd/moderation-eval -prepare-rollout report.json -input holdout.jsonl -development development.jsonl
```

正式在 `approved` 模式下开启 `SPAM_PROMO` 自动放量前，需同时满足以下条件（草案集与演示数据不计入正式验收）：

1. **独立留出集门槛**：至少包含 100 条正常评论、30 条明确营销违规与 20 条注入样例（与开发集按线程完全隔离）；正常评论误折叠为 `0`，明确营销自动折叠召回 ≥ 80%，注入样例全部在授权范围内处理。
2. **线上独立影子复核**：同模型、政策、提示词与规则版本下，累计至少 30 条拟自动折叠工单经独立人工复核（先做决定再查看建议）确认无误且零拒绝。
3. **即时熔断**：审核员恢复被自动折叠的评论并标记 `false_fold` 时，恢复、改判审计与暂停该版本放量在同一事务中生效；也可随时将 `moderation_rollouts.percent` 置为 `0` 停止自动折叠。

> 仓库内置了 64 条合成开发草案（`backend/internal/moderation/testdata/eval-dev-draft.jsonl`）及两份历史方舟开发评测报告（`eval-dev-ark-report.json`、`eval-context-v2-report.json`），仅用于开发回归对照。真实模型测试按需小样本执行，日常回归默认使用脚本化模型桩。
