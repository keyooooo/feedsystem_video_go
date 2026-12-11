import { useCallback, useEffect, useRef, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { Database, Flame, Heart, Search as SearchIcon, Sparkles } from "lucide-react";
import { ApiError } from "../api/client";
import { searchVideos } from "../api/search";
import type {
  HighlightSegment,
  SearchSort,
  SearchVideoItem,
  TagFacet,
} from "../api/types";
import { mediaPath } from "./directUploadConfig";
import { Empty, ErrorBox, useSession } from "./ui";
import s from "./SearchPage.module.css";

const sortOptions: { value: SearchSort; label: string }[] = [
  { value: "relevance", label: "综合" },
  { value: "latest", label: "最新" },
  { value: "hottest", label: "最热" },
];

function parseSort(raw: string | null): SearchSort {
  if (raw === "latest" || raw === "hottest" || raw === "relevance") return raw;
  return "relevance";
}

function formatDate(unixSeconds: number): string {
  if (!unixSeconds || unixSeconds <= 0) return "";
  const date = new Date(unixSeconds * 1000);
  if (Number.isNaN(date.getTime())) return "";
  const y = date.getFullYear();
  const m = String(date.getMonth() + 1).padStart(2, "0");
  const d = String(date.getDate()).padStart(2, "0");
  return `${y}-${m}-${d}`;
}

export function HighlightedText({
  segments,
  fallback,
}: {
  segments?: HighlightSegment[];
  fallback?: string;
}) {
  if (!segments || segments.length === 0) {
    return <>{fallback ?? ""}</>;
  }
  return (
    <>
      {segments.map((seg, idx) =>
        seg.matched ? (
          <mark key={idx} className={s.mark}>
            {seg.text}
          </mark>
        ) : (
          <span key={idx}>{seg.text}</span>
        ),
      )}
    </>
  );
}

function SearchCover({ url, title }: { url: string; title: string }) {
  const [failedSrc, setFailedSrc] = useState<string | null>(null);
  const src = mediaPath(url);
  if (!src || failedSrc === src) {
    return <div className={s.coverFallback}>暂无封面</div>;
  }
  return (
    <img
      src={src}
      alt={title}
      className={s.coverImg}
      loading="lazy"
      onError={() => setFailedSrc(src)}
    />
  );
}

export default function SearchPage() {
  const [params, setParams] = useSearchParams();
  const session = useSession();

  const query = (params.get("q") ?? "").trim();
  const tag = (params.get("tag") ?? "").trim();
  const sort = parseSort(params.get("sort"));

  const [items, setItems] = useState<SearchVideoItem[]>([]);
  const [facets, setFacets] = useState<TagFacet[]>([]);
  const [total, setTotal] = useState(0);
  const [hasMore, setHasMore] = useState(false);
  const [nextCursor, setNextCursor] = useState("");
  const [engine, setEngine] = useState<"elasticsearch" | "mysql" | null>(null);
  const [degraded, setDegraded] = useState(false);
  const [loading, setLoading] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [cursorConflict, setCursorConflict] = useState(false);

  const generationRef = useRef(0);
  const abortRef = useRef<AbortController | null>(null);

  const runSearch = useCallback(
    async (cursor: string, append: boolean) => {
      abortRef.current?.abort();
      const controller = new AbortController();
      abortRef.current = controller;
      const gen = ++generationRef.current;

      if (append) {
        setLoadingMore(true);
      } else {
        setLoading(true);
        setCursorConflict(false);
      }
      setError(null);

      try {
        const res = await searchVideos(
          {
            query: query || undefined,
            tag: tag || undefined,
            sort,
            limit: 12,
            cursor: cursor || undefined,
          },
          controller.signal,
        );
        if (gen !== generationRef.current) return;
        setItems((prev) => {
          if (!append) return res.items;
          const seen = new Set(prev.map((item) => item.id));
          return [...prev, ...res.items.filter((item) => !seen.has(item.id))];
        });
        setFacets(res.facets.tags);
        setTotal(res.total);
        setHasMore(res.has_more);
        setNextCursor(res.next_cursor ?? "");
        setEngine(res.engine);
        setDegraded(res.degraded);
      } catch (err) {
        if (controller.signal.aborted || gen !== generationRef.current) return;
        if (append && err instanceof ApiError && err.status === 409) {
          setCursorConflict(true);
          return;
        }
        setError(err);
      } finally {
        if (gen === generationRef.current) {
          setLoading(false);
          setLoadingMore(false);
        }
      }
    },
    [query, tag, sort],
  );

  useEffect(() => {
    void runSearch("", false);
    return () => {
      generationRef.current += 1;
      abortRef.current?.abort();
    };
  }, [runSearch, session.revision]);

  const updateParams = (patch: { sort?: SearchSort; tag?: string | null }) => {
    const next = new URLSearchParams(params);
    if (patch.sort !== undefined) {
      if (patch.sort === "relevance") next.delete("sort");
      else next.set("sort", patch.sort);
    }
    if (patch.tag !== undefined) {
      if (!patch.tag) next.delete("tag");
      else next.set("tag", patch.tag);
    }
    setParams(next);
  };

  const heading = query
    ? `搜索“${query}”`
    : tag
      ? `话题 #${tag}`
      : "探索全部视频";

  return (
    <section className={s.page} aria-label="视频搜索结果">
      <header className={s.headerRow}>
        <div className={s.titleGroup}>
          <h1>{heading}</h1>
          {!loading && !error && (
            <span className={s.summary}>共 {total} 条结果</span>
          )}
        </div>
        {engine && (
          <span
            className={`${s.engineBadge} ${
              engine === "elasticsearch"
                ? s.engineEs
                : degraded
                  ? s.engineDegraded
                  : ""
            }`}
            title={
              degraded
                ? "Elasticsearch 暂不可用，已自动降级为 MySQL 检索"
                : engine === "elasticsearch"
                  ? "由 Elasticsearch + IK 中文分词提供检索"
                  : "当前使用 MySQL 检索模式"
            }
          >
            {engine === "elasticsearch" ? (
              <>
                <Sparkles size={14} aria-hidden="true" />
                <span>Elasticsearch</span>
              </>
            ) : degraded ? (
              <>
                <Database size={14} aria-hidden="true" />
                <span>MySQL 降级</span>
              </>
            ) : (
              <>
                <Database size={14} aria-hidden="true" />
                <span>MySQL 检索</span>
              </>
            )}
          </span>
        )}
      </header>

      <div className={s.controls}>
        <div className={s.sortTabs} role="tablist" aria-label="排序方式">
          {sortOptions.map((opt) => {
            const active = sort === opt.value;
            return (
              <button
                key={opt.value}
                type="button"
                role="tab"
                aria-selected={active}
                className={`${s.sortTab} ${active ? s.sortTabActive : ""}`}
                onClick={() => updateParams({ sort: opt.value })}
              >
                {opt.label}
              </button>
            );
          })}
        </div>
      </div>

      {(facets.length > 0 || tag) && (
        <div className={s.facetsBar} aria-label="热门话题筛选">
          <span className={s.facetsLabel}>话题筛选：</span>
          {tag && !facets.some((f) => f.name === tag) && (
            <button
              type="button"
              className={`${s.facetChip} ${s.facetChipActive}`}
              aria-pressed="true"
              onClick={() => updateParams({ tag: null })}
            >
              <span>#{tag}</span>
            </button>
          )}
          {facets.map((facet) => {
            const active = tag === facet.name;
            return (
              <button
                key={facet.name}
                type="button"
                className={`${s.facetChip} ${active ? s.facetChipActive : ""}`}
                aria-pressed={active}
                onClick={() =>
                  updateParams({ tag: active ? null : facet.name })
                }
              >
                <span>#{facet.name}</span>
                <span className={s.facetCount}>{facet.count}</span>
              </button>
            );
          })}
        </div>
      )}

      <ErrorBox error={error} retry={() => void runSearch("", false)} />

      {loading ? (
        <div className={s.skeletonGrid} role="status" aria-label="正在搜索视频">
          {Array.from({ length: 6 }).map((_, idx) => (
            <div key={idx} className={s.skeletonCard} />
          ))}
        </div>
      ) : items.length === 0 ? (
        !error && (
          <Empty title="没有找到匹配的视频">
            <p className={s.summary}>
              {query || tag
                ? "试试更换关键词、减少筛选条件，或浏览全部视频。"
                : "还没有可搜索的视频，去发布第一条作品吧。"}
            </p>
            {(query || tag) && (
              <button
                type="button"
                onClick={() => {
                  const next = new URLSearchParams();
                  if (sort !== "relevance") next.set("sort", sort);
                  setParams(next);
                }}
              >
                <SearchIcon size={16} aria-hidden="true" /> 清除筛选条件
              </button>
            )}
          </Empty>
        )
      ) : (
        <>
          <div className={s.grid}>
            {items.map((item) => (
              <article key={item.id} className={s.card}>
                <Link
                  to={`/video/${item.id}`}
                  className={s.coverLink}
                  aria-label={item.title}
                >
                  <SearchCover url={item.cover_url} title={item.title} />
                </Link>
                <div className={s.cardBody}>
                  <Link to={`/video/${item.id}`} className={s.cardTitle}>
                    <HighlightedText
                      segments={item.highlight?.title}
                      fallback={item.title}
                    />
                  </Link>
                  {(item.description || item.highlight?.description) && (
                    <p className={s.cardDesc}>
                      <HighlightedText
                        segments={item.highlight?.description}
                        fallback={item.description}
                      />
                    </p>
                  )}
                  {item.tags.length > 0 && (
                    <div className={s.tagRow}>
                      {item.tags.slice(0, 4).map((t) => (
                        <button
                          key={t}
                          type="button"
                          className={s.tagBtn}
                          onClick={() =>
                            updateParams({ tag: tag === t ? null : t })
                          }
                        >
                          #{t}
                        </button>
                      ))}
                    </div>
                  )}
                  <div className={s.metaRow}>
                    <Link
                      to={`/u/${item.author.id}`}
                      className={s.authorLink}
                    >
                      @{item.author.username}
                    </Link>
                    <div className={s.stats}>
                      <span
                        className={`${s.likes} ${item.is_liked ? s.liked : ""}`}
                        aria-label={`点赞数 ${item.likes_count}`}
                      >
                        <Heart size={14} aria-hidden="true" />
                        {item.likes_count}
                      </span>
                      {item.popularity > 0 && (
                        <span
                          className={s.likes}
                          aria-label={`热度 ${item.popularity}`}
                        >
                          <Flame size={14} aria-hidden="true" />
                          {item.popularity}
                        </span>
                      )}
                      {item.create_time > 0 && (
                        <span>{formatDate(item.create_time)}</span>
                      )}
                    </div>
                  </div>
                </div>
              </article>
            ))}
          </div>

          {cursorConflict && (
            <div className={s.conflictBox} role="alert">
              <span>搜索引擎发生降级切换，当前分页游标已失效。</span>
              <button
                type="button"
                onClick={() => void runSearch("", false)}
              >
                重新从第一页加载
              </button>
            </div>
          )}

          {hasMore && !cursorConflict && (
            <div className={s.loadMoreRow}>
              <button
                type="button"
                disabled={loadingMore}
                onClick={() => void runSearch(nextCursor, true)}
              >
                {loadingMore ? "加载中…" : "加载更多"}
              </button>
            </div>
          )}
        </>
      )}
    </section>
  );
}
