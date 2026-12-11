import { postJson } from "./client";
import { listOrEmpty } from "./normalize";
import type {
  HighlightSegment,
  SearchVideoItem,
  SearchVideosRequest,
  SearchVideosResponse,
  TagFacet,
} from "./types";

function normalizeSegments(
  segments: HighlightSegment[] | null | undefined,
): HighlightSegment[] | undefined {
  if (!Array.isArray(segments) || segments.length === 0) return undefined;
  return segments
    .filter((seg) => seg && typeof seg.text === "string" && seg.text.length > 0)
    .map((seg) => ({ text: seg.text, matched: Boolean(seg.matched) }));
}

function normalizeSearchItem(value: SearchVideoItem): SearchVideoItem {
  const titleSegments = normalizeSegments(value.highlight?.title);
  const descSegments = normalizeSegments(value.highlight?.description);
  return {
    ...value,
    id: Number(value.id ?? 0),
    author: {
      id: Number(value.author?.id ?? 0),
      username: value.author?.username || "匿名用户",
    },
    title: value.title || "未命名视频",
    description: value.description || "",
    play_url: value.play_url || "",
    cover_url: value.cover_url || "",
    create_time: Number(value.create_time ?? 0),
    likes_count: Number(value.likes_count ?? 0),
    popularity: Number(value.popularity ?? 0),
    is_liked: Boolean(value.is_liked),
    tags: listOrEmpty(value.tags).filter(
      (tag): tag is string => typeof tag === "string" && tag.length > 0,
    ),
    highlight:
      titleSegments || descSegments
        ? { title: titleSegments, description: descSegments }
        : undefined,
  };
}

function normalizeFacets(tags: TagFacet[] | null | undefined): TagFacet[] {
  return listOrEmpty(tags)
    .filter((t) => t && typeof t.name === "string" && t.name.length > 0)
    .map((t) => ({ name: t.name, count: Number(t.count ?? 0) }));
}

export async function searchVideos(
  input: SearchVideosRequest,
  signal?: AbortSignal,
): Promise<SearchVideosResponse> {
  const res = await postJson<SearchVideosResponse>("/search/videos", input, {
    signal,
  });
  return {
    items: listOrEmpty(res.items).map(normalizeSearchItem),
    total: Number(res.total ?? 0),
    has_more: Boolean(res.has_more),
    next_cursor: res.next_cursor || "",
    facets: {
      tags: normalizeFacets(res.facets?.tags),
    },
    engine: res.engine === "elasticsearch" ? "elasticsearch" : "mysql",
    degraded: Boolean(res.degraded),
  };
}
