# 评论审核与治理 Agent

本专题记录基于 CloudWeGo Eino 的评论举报、并发取证、智能决策与人工终审体系。当前已交付举报受理、自动取证与只读补证、明确营销评论自动折叠、转人工、人工改判与删除，以及站内结果通知闭环。

## 活跃文档

- [设计规格（CONTENT_MODERATION_SPEC.md）](CONTENT_MODERATION_SPEC.md)：业务边界、三种运行模式（`approved` / `threshold` / `shadow`）、状态机、Eino 图与终结工具契约、数据表、HTTP/SSE 接口及离线评测放量门槛。
- [运行与演示手册（CONTENT_MODERATION_RUNBOOK.md）](CONTENT_MODERATION_RUNBOOK.md)：环境变量配置、审核员授权、最短演示步骤、阈值自动折叠验证、本地测试与真实中间件回归。

## 历史归档

- [自动决策阶段开发计划与演示记录](../archive/moderation-automation-plan.md)：第一阶段终结工具与人工删除的增量拆解及演示记录。
- [影子版验收记录（2026-11-24）](../archive/moderation-shadow-acceptance-2026-11-24.md)：早期影子审核与阈值模式的隔离复验记录。
