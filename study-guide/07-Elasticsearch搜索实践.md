# 07 Elasticsearch 搜索实践：从分词、DSL 到零停机重建

这一章带你用本项目真实跑通一条完整的 Elasticsearch 8.x 检索与异步同步链路。建议打开 Kibana Dev Tools 和对应源码文件对照着练，边发请求边看 ES 内部发生了什么。

---

## 一、先启动本地 ES + IK + Kibana 环境

为了保护 2C2G 生产环境，ES 和 Kibana 放在 `docker-compose.yml` 的可选 `search` profile 下，默认 `docker compose up` 不会启动它们。本地学习时这样拉起：

```bash
# 1. 启动基础中间件 + ES(含 analysis-ik) + Kibana
docker compose --profile search up -d --build --wait mysql redis rabbitmq elasticsearch kibana

# 2. 确认 ES 健康
curl -fsS http://127.0.0.1:9200/_cluster/health?pretty
```

| 入口 | 地址 | 用途 |
| --- | --- | --- |
| Elasticsearch API | `http://127.0.0.1:9200` | REST 接口与 `_analyze` / `_search` / `_bulk` |
| Kibana Dev Tools | `http://127.0.0.1:5601/app/dev_tools#/console` | 交互式编写 DSL、查看 Mapping 和分片 |

本机启动 Go 进程并开启 ES：

```bash
# 终端 1 · API（开启 ES 搜索）
cd backend
ELASTICSEARCH_ENABLED=true CONFIG_PATH=configs/config.compose-local.yaml go run ./cmd

# 终端 2 · Worker（开启 RabbitMQ 同步 + 30s 差量计数刷新）
cd backend
ELASTICSEARCH_ENABLED=true CONFIG_PATH=configs/config.compose-local.yaml go run ./cmd/worker

# 终端 3 · 若数据库里已有历史视频，跑一次全量重建与别名切换
cd backend
CONFIG_PATH=configs/config.compose-local.yaml go run ./cmd/search-reindex -prune
```

> 对应源码入口：
> - ES 客户端与健康检查：`backend/internal/search/client.go`
> - 索引 Mapping、别名与 Bulk：`backend/internal/search/index.go`
> - 原生 JSON DSL 与结构化高亮：`backend/internal/search/query.go`
> - MySQL 降级检索：`backend/internal/search/repo.go`
> - 业务编排与故障降级：`backend/internal/search/service.go`
> - MQ 同步与 30s 差量计数刷新：`backend/internal/worker/searchworker.go`
> - 零停机重建 CLI：`backend/cmd/search-reindex/main.go`
> - 前端搜索结果页：`frontend/src/react/SearchPage.tsx`

---

## 二、六个必做实验（在 Kibana Dev Tools 亲手敲一遍）

### 实验 1：对比 `standard`、`ik_max_word` 和 `ik_smart` 分词

把下面三条请求依次贴到 Kibana Dev Tools 执行，观察中文切词差异：

```json
POST _analyze
{
  "analyzer": "standard",
  "text": "Go语言高并发短视频架构"
}

POST _analyze
{
  "analyzer": "ik_max_word",
  "text": "Go语言高并发短视频架构"
}

POST _analyze
{
  "analyzer": "ik_smart",
  "text": "Go语言高并发短视频架构"
}
```

**你要看懂的关键点**：
- `standard` 把中文按单字切开，搜“视频”可能会误召回只含“视”和“频”的无关内容。
- 我们在 `VideoIndexMapping`（`backend/internal/search/index.go`）里采用 **写入用 `ik_max_word`（细粒度、保召回）+ 查询用 `ik_smart`（粗粒度、保精准）**，这是中文检索最标准的组合。

---

### 实验 2：查看 Mapping 与 Multi-fields（一字段多用途）

```json
GET videos/_mapping
```

留意 `tags` 和 `play_url` 这两类典型设计：
1. `tags` 主类型是 `keyword`（供 `post_filter` 精确筛选和 `terms` 聚合统计），同时配了子字段 `tags.text`（供 `multi_match` 全文检索命中话题词）。
2. `play_url`、`cover_url` 设了 `"index": false`：只存 `_source` 不建倒排索引，省内存和磁盘。

---

### 实验 3：亲手跑一遍项目的检索 DSL（加权 + `function_score` + `post_filter` + 高亮 + 聚合）

在网页发布两条带 `#Go`、`#后端` 话题的视频后，到 Kibana 执行下面这条与 `BuildSearchDSL` 一一对应的查询：

```json
POST videos/_search
{
  "size": 10,
  "track_total_hits": true,
  "query": {
    "function_score": {
      "query": {
        "bool": {
          "must": [
            {
              "multi_match": {
                "query": "Go 并发",
                "fields": ["title^3", "tags.text^2.5", "description^1.5", "username^1.2"],
                "type": "best_fields"
              }
            }
          ]
        }
      },
      "functions": [
        {
          "field_value_factor": {
            "field": "popularity",
            "modifier": "log1p",
            "factor": 0.2,
            "missing": 0
          }
        },
        {
          "gauss": {
            "create_time": {
              "origin": 1765460000000,
              "scale": "30d",
              "decay": 0.5
            }
          }
        }
      ],
      "score_mode": "sum",
      "boost_mode": "multiply"
    }
  },
  "post_filter": {
    "term": { "tags": "后端" }
  },
  "sort": [
    { "_score": { "order": "desc" } },
    { "id": { "order": "desc" } }
  ],
  "highlight": {
    "encoder": "html",
    "pre_tags": ["<em>"],
    "post_tags": ["</em>"],
    "fields": {
      "title": { "number_of_fragments": 0 },
      "description": { "fragment_size": 160, "number_of_fragments": 1 }
    }
  },
  "aggs": {
    "top_tags": {
      "terms": { "field": "tags", "size": 10 }
    }
  }
}
```

**动手对比两个细节**：
1. 把 `"post_filter"` 改成 `"bool.filter"` 再跑一次，观察 `aggregations.top_tags.buckets` 的变化——你会立刻明白为什么搜索页筛选标签要用 `post_filter`（保留同级话题计数）。
2. 在查询顶层加上 `"explain": true`，看 ES 如何把 BM25 文本分、`log1p(popularity)` 和 `gauss` 时间衰减乘出最终 `_score`。

---

### 实验 4：体验 `search_after` 深度分页与时间锚点

1. 取上一步返回里最后一条 hit 的 `"sort": [score, id]`。
2. 把它作为 `"search_after": [score, id]` 传给下一次 `POST videos/_search`，同时保持 `"origin"` 不变。
3. 思考：如果 `origin` 不传（默认 `now`），两页之间隔了 5 秒，所有文档的 `_score` 都会微微下降，第二页就可能把第一页最后一条再查出来一次。这就是 `Service.SearchVideos` 把首屏 `anchor_ms` 编进不透明 `cursor` 的原因。

---

### 实验 5：验证「Outbox + MQ 异步同步」与「30s 差量计数刷新」

1. 在网页发布一条新视频，观察：
   - MySQL `publishVideo` 在同一事务写 `videos`、`video_tags` 和 `outbox_msgs`；
   - API 进程 `OutboxPoller` 发到 RabbitMQ Topic 交换机 `video.timeline.events`；
   - Redis 时间线队列 `video.timeline.update.queue` 和 ES 同步队列 `video.search.index.queue` **各自独立消费**（一发多收）；
   - 打开 `http://127.0.0.1:15672` 在 RabbitMQ 管理台能直观看到同一个交换机绑了两条队列。
2. 给这条视频点个赞，等 30 秒看 Worker 日志里的 `search counter sync: updated=1 missing=0`；再等 30 秒不点赞，日志不再刷屏（因为 `CounterSyncLoop` 内存记录了上次同步值，未变动的视频不发 `_bulk`，且 `doc_as_upsert: false` 防止半残文档）。

---

### 实验 6：零停机重建索引与故障降级演练

1. **零停机重建**：
   ```bash
   cd backend
   CONFIG_PATH=configs/config.compose-local.yaml go run ./cmd/search-reindex
   ```
   去 Kibana 查 `GET _cat/aliases/videos?v` 和 `GET _cat/indices/videos*?v`，可以看到新版本索引 `videos_v<时间戳>` 已接管别名 `videos`，旧索引仍保留便于回滚；加上 `-prune` 参数会自动清理旧索引。
2. **故障自动降级**：
   - 执行 `docker compose --profile search stop elasticsearch`；
   - 刷新前端 `/search?q=...` 页面，观察右上角徽标从 **`Elasticsearch`** 自动变为 **`MySQL 降级`**，搜索仍然可用；
   - 重新 `docker compose --profile search start elasticsearch`，刷新后自动恢复 **`Elasticsearch`**。

---

## 三、面试高频追问（对着本项目源码回答）

1. **为什么不直接在 `VideoService.Publish` 里双写 MySQL 和 ES？**
   - 直接双写无法保证事务原子性（MySQL 回滚但 ES 已写入，或 MySQL 成功但 ES 超时），还拖慢发布接口耗时。本项目复用已有本地事务表 `OutboxMsg` + RabbitMQ Topic 广播，由独立 Worker 幂等写入 ES（`_doc/{video_id}`），兼顾一致性与吞吐。
2. **为什么点赞时不实时更新 ES，而是每 30 秒批量差量刷新？**
   - ES 底层是不可变 Lucene Segment，单条更新会触发旧文档标记删除 + 新文档写入 + 段合并，高频点赞会造成严重写放大。每 30 秒差量 `_bulk` Partial Update（`doc_as_upsert: false`）把写压力降几个数量级，同时查询结果页从 MySQL 批量补齐展示态点赞数和 `is_liked`。
3. **为什么选 `search_after` 而不是 `from + size`？综合排序用 `search_after` 踩过什么坑？**
   - `from + size` 在深度分页时每个分片要排 `from + size` 条再汇总，默认超过 10,000 条直接报错。用 `search_after` 必须加唯一 tie-breaker（`id`），且如果 `function_score` 包含时间衰减，必须把首屏 `anchor_ms` 锁进游标，否则跨页分数漂移会导致重复。
4. **如何修改已有索引的 Mapping（例如把某字段从 `standard` 改成 `ik_max_word`）？**
   - ES 不允许就地修改已有字段类型或分词器。标准做法是「读写一律走 Alias（`videos`）→ 建新版本索引 → Bulk 全量灌库 → 原子 `_aliases` 切换 → 补追重建窗口内的新增数据 → 确认无误后删旧索引」，对应本项目的 `backend/cmd/search-reindex/main.go`。
5. **ES 返回的高亮片段怎么防止 XSS？**
   - 如果直接 `dangerouslySetInnerHTML`，恶意标题里的 `<img onerror=...>` 会执行脚本；如果开了 `encoder: "html"` 又直接字符串切 `<em>`，普通标题里的 `&` 和 `/` 会二次转义显示成 `&amp;`。本项目在 Go 层先按 `<em>` 切分再 `html.UnescapeString` 转成结构化片段 `[{text, matched}]`，前端只渲染纯文本和 `<mark>`。
