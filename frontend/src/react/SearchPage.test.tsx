// @vitest-environment jsdom
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import SearchPage from "./SearchPage";
import { ApiError } from "../api/client";
import type { SearchVideosRequest, SearchVideosResponse } from "../api/types";

const searchVideosMock = vi.fn<
  (
    input: SearchVideosRequest,
    signal?: AbortSignal,
  ) => Promise<SearchVideosResponse>
>();

vi.mock("../api/search", () => ({
  searchVideos: (input: SearchVideosRequest, signal?: AbortSignal) =>
    searchVideosMock(input, signal),
}));

function renderSearch(initialEntry = "/search?q=Go") {
  return render(
    <MemoryRouter initialEntries={[initialEntry]}>
      <Routes>
        <Route path="/search" element={<SearchPage />} />
        <Route path="/video/:id" element={<div>视频详情页</div>} />
        <Route path="/u/:id" element={<div>作者主页</div>} />
      </Routes>
    </MemoryRouter>,
  );
}

describe("SearchPage", () => {
  beforeEach(() => {
    searchVideosMock.mockReset();
  });

  afterEach(() => {
    cleanup();
  });

  it("renders structured highlights safely without XSS or HTML double-encoding", async () => {
    searchVideosMock.mockResolvedValueOnce({
      items: [
        {
          id: 42,
          author: { id: 7, username: "alice" },
          title: "Go/React & 泛型 <img src=x onerror=alert(1)>",
          description: "从零讲透并发",
          play_url: "/static/42.mp4",
          cover_url: "/static/42.jpg",
          create_time: 1730000000,
          likes_count: 15,
          popularity: 30,
          is_liked: true,
          tags: ["后端", "Go"],
          highlight: {
            title: [
              { text: "Go", matched: true },
              {
                text: "/React & 泛型 <img src=x onerror=alert(1)>",
                matched: false,
              },
            ],
          },
        },
      ],
      total: 1,
      has_more: false,
      facets: {
        tags: [
          { name: "后端", count: 5 },
          { name: "Go", count: 3 },
        ],
      },
      engine: "elasticsearch",
      degraded: false,
    });

    const { container } = renderSearch("/search?q=Go");

    await waitFor(() => {
      expect(screen.getByText("Elasticsearch")).toBeInTheDocument();
    });

    const marks = container.querySelectorAll("mark");
    expect(marks).toHaveLength(1);
    expect(marks[0]).toHaveTextContent("Go");
    expect(
      screen.getByText("/React & 泛型 <img src=x onerror=alert(1)>"),
    ).toBeInTheDocument();
    // Only the video cover image should exist, never an injected XSS <img>.
    expect(container.querySelectorAll('img[src="x"]')).toHaveLength(0);
    expect(screen.getByText("共 1 条结果")).toBeInTheDocument();
  });

  it("updates sort and toggles tag facet filter", async () => {
    const user = userEvent.setup();
    const baseResponse: SearchVideosResponse = {
      items: [],
      total: 0,
      has_more: false,
      facets: { tags: [{ name: "后端", count: 4 }] },
      engine: "elasticsearch",
      degraded: false,
    };
    searchVideosMock.mockResolvedValue(baseResponse);

    renderSearch("/search?q=Go");
    await waitFor(() => expect(searchVideosMock).toHaveBeenCalledTimes(1));
    expect(searchVideosMock).toHaveBeenNthCalledWith(
      1,
      expect.objectContaining({ query: "Go", sort: "relevance" }),
      expect.any(AbortSignal),
    );

    await user.click(screen.getByRole("tab", { name: "最新" }));
    await waitFor(() => expect(searchVideosMock).toHaveBeenCalledTimes(2));
    expect(searchVideosMock).toHaveBeenNthCalledWith(
      2,
      expect.objectContaining({ query: "Go", sort: "latest" }),
      expect.any(AbortSignal),
    );

    await user.click(screen.getByRole("button", { name: /#后端/ }));
    await waitFor(() => expect(searchVideosMock).toHaveBeenCalledTimes(3));
    expect(searchVideosMock).toHaveBeenNthCalledWith(
      3,
      expect.objectContaining({ query: "Go", sort: "latest", tag: "后端" }),
      expect.any(AbortSignal),
    );

    // Clicking active tag toggles it off.
    await user.click(screen.getByRole("button", { name: /#后端/ }));
    await waitFor(() => expect(searchVideosMock).toHaveBeenCalledTimes(4));
    expect(searchVideosMock).toHaveBeenNthCalledWith(
      4,
      expect.objectContaining({ query: "Go", sort: "latest", tag: undefined }),
      expect.any(AbortSignal),
    );
  });

  it("loads next page with cursor, shows degraded badge, and handles 409 conflict", async () => {
    const user = userEvent.setup();
    searchVideosMock
      .mockResolvedValueOnce({
        items: [
          {
            id: 1,
            author: { id: 1, username: "u1" },
            title: "第一条",
            play_url: "/1.mp4",
            cover_url: "",
            create_time: 1730000000,
            likes_count: 1,
            popularity: 2,
            is_liked: false,
            tags: [],
          },
        ],
        total: 2,
        has_more: true,
        next_cursor: "cursor-page-2",
        facets: { tags: [] },
        engine: "mysql",
        degraded: true,
      })
      .mockRejectedValueOnce(new ApiError("cursor expired", 409))
      .mockResolvedValueOnce({
        items: [
          {
            id: 2,
            author: { id: 2, username: "u2" },
            title: "刷新后的第一条",
            play_url: "/2.mp4",
            cover_url: "",
            create_time: 1730000100,
            likes_count: 3,
            popularity: 5,
            is_liked: false,
            tags: [],
          },
        ],
        total: 1,
        has_more: false,
        facets: { tags: [] },
        engine: "mysql",
        degraded: true,
      });

    renderSearch("/search?q=测试");

    await waitFor(() => {
      expect(screen.getByText("MySQL 降级")).toBeInTheDocument();
      expect(screen.getByText("第一条")).toBeInTheDocument();
    });

    await user.click(screen.getByRole("button", { name: "加载更多" }));
    await waitFor(() => {
      expect(
        screen.getByText("搜索引擎发生降级切换，当前分页游标已失效。"),
      ).toBeInTheDocument();
    });
    expect(searchVideosMock).toHaveBeenNthCalledWith(
      2,
      expect.objectContaining({ cursor: "cursor-page-2" }),
      expect.any(AbortSignal),
    );

    await user.click(screen.getByRole("button", { name: "重新从第一页加载" }));
    await waitFor(() => {
      expect(screen.getByText("刷新后的第一条")).toBeInTheDocument();
    });
  });
});
