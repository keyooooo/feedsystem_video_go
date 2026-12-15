// @vitest-environment jsdom
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { postJson } from "../api/client";
import {
  SHOWCASE_READ_ONLY_CODE,
  showcaseStore,
} from "../session/showcase";
import {
  ComplianceFooter,
  ShowcaseNoticeDialog,
  ShowcaseRouteGuard,
} from "./ShowcaseCompliance";

beforeEach(() => {
  cleanup();
  showcaseStore.getState().resetForTest({
    showcaseMode: false,
    icpRecord: "",
    mpsRecord: "",
    mpsCode: "",
    dialogOpen: false,
    dialogTitle: "",
  });
});

afterEach(() => {
  vi.restoreAllMocks();
});

test("footer hides when showcase mode and filing numbers are all empty", () => {
  const { container } = render(<ComplianceFooter />);
  expect(container.querySelector("footer")).toBeNull();
});

test("footer displays disclaimer, ICP link, and opens centered notice modal", () => {
  showcaseStore.getState().resetForTest({
    showcaseMode: true,
    icpRecord: "粤ICP备2026188908号",
    mpsRecord: "粤公网安备44088102000295号",
    mpsCode: "44088102000295",
  });

  render(
    <>
      <ComplianceFooter />
      <ShowcaseNoticeDialog />
    </>,
  );

  const icpLink = screen.getByRole("link", { name: "粤ICP备2026188908号" });
  expect(icpLink.getAttribute("href")).toBe("https://beian.miit.gov.cn/");
  expect(icpLink.getAttribute("target")).toBe("_blank");

  const mpsLink = screen.getByRole("link", {
    name: "粤公网安备44088102000295号",
  });
  expect(mpsLink.getAttribute("href")).toBe(
    "https://beian.mps.gov.cn/#/query/webSearch?code=44088102000295",
  );
  expect(mpsLink.querySelector("img")).toBeTruthy();

  expect(screen.getByText(/免责声明/)).toBeTruthy();
  expect(screen.queryByRole("dialog")).toBeNull();

  fireEvent.click(screen.getByRole("button", { name: "合规说明" }));
  expect(
    screen.getByRole("dialog", { name: "项目展示与免责声明" }),
  ).toBeTruthy();

  fireEvent.click(screen.getByRole("button", { name: "我知道了" }));
  expect(screen.queryByRole("dialog")).toBeNull();

  cleanup();
  render(<ComplianceFooter placement="sidebar" />);
  expect(
    screen.getByRole("link", { name: "粤ICP备2026188908号" }),
  ).toBeTruthy();
  expect(screen.getByText(/免责声明/)).toBeTruthy();
});

test("backend 403 SHOWCASE_READ_ONLY response triggers centered compliance dialog", async () => {
  const notice = "因备案合规要求，暂不开放该交互接口。";
  vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(
    new Response(
      JSON.stringify({ code: SHOWCASE_READ_ONLY_CODE, error: notice }),
      {
        status: 403,
        headers: { "Content-Type": "application/json" },
      },
    ),
  );

  render(<ShowcaseNoticeDialog />);

  await expect(postJson("/comment/publish", { content: "hi" })).rejects.toThrow(
    notice,
  );

  await waitFor(() => {
    expect(screen.getByRole("dialog")).toBeTruthy();
    expect(screen.getByText(notice)).toBeTruthy();
  });
});

test("ShowcaseRouteGuard redirects blocked interactive routes home and opens modal", async () => {
  showcaseStore.getState().resetForTest({
    showcaseMode: true,
    icpRecord: "粤ICP备2026188908号",
  });

  render(
    <MemoryRouter initialEntries={["/video"]}>
      <Routes>
        <Route path="/" element={<div>首页内容</div>} />
        <Route
          path="/video"
          element={
            <ShowcaseRouteGuard action="视频发布">
              <div>上传页</div>
            </ShowcaseRouteGuard>
          }
        />
      </Routes>
      <ShowcaseNoticeDialog />
    </MemoryRouter>,
  );

  await waitFor(() => {
    expect(screen.getByText("首页内容")).toBeTruthy();
    expect(screen.queryByText("上传页")).toBeNull();
    expect(
      screen.getByRole("dialog", { name: "视频发布暂未开放" }),
    ).toBeTruthy();
  });
});
