import { useEffect } from "react";
import { Navigate } from "react-router-dom";
import * as Dialog from "@radix-ui/react-dialog";
import { ShieldAlert, X } from "lucide-react";
import { useStore } from "zustand";
import { showcaseStore } from "../session/showcase";
import mpsBadge from "./mps-badge.png";
import s from "./ShowcaseCompliance.module.css";

export const useShowcase = () => useStore(showcaseStore);

export function hasComplianceFooter(state: {
  showcaseMode: boolean;
  icpRecord: string;
  mpsRecord: string;
}) {
  return Boolean(state.showcaseMode || state.icpRecord || state.mpsRecord);
}

export function ShowcaseNoticeDialog() {
  const {
    dialogOpen,
    dialogTitle,
    dialogMessage,
    icpRecord,
    mpsRecord,
    closeNotice,
  } = useShowcase();

  const title = dialogTitle || "当前交互功能暂未开放";

  return (
    <Dialog.Root
      open={dialogOpen}
      onOpenChange={(open) => {
        if (!open) closeNotice();
      }}
    >
      <Dialog.Portal>
        <Dialog.Overlay className={s.overlay} />
        <Dialog.Content className={s.dialog}>
          <div className={s.header}>
            <div className={s.titleRow}>
              <span className={s.iconBadge} aria-hidden="true">
                <ShieldAlert size={20} />
              </span>
              <Dialog.Title className={s.title}>{title}</Dialog.Title>
            </div>
            <Dialog.Close asChild>
              <button
                type="button"
                className={s.closeButton}
                aria-label="关闭提示"
              >
                <X size={18} />
              </button>
            </Dialog.Close>
          </div>
          <Dialog.Description className={s.body}>
            {dialogMessage}
          </Dialog.Description>
          <p className={s.subnote}>
            本站仅用于个人技术项目展示与求职演示（非商业运营），展示视频均为站长预置合规素材；您仍可正常浏览站内视频播放、热榜、榜单及作者主页。
          </p>
          {(icpRecord || mpsRecord) && (
            <p className={s.meta}>
              备案信息：{icpRecord}
              {icpRecord && mpsRecord ? " · " : ""}
              {mpsRecord}
            </p>
          )}
          <div className={s.actions}>
            <Dialog.Close asChild>
              <button type="button" className={s.confirmButton}>
                我知道了
              </button>
            </Dialog.Close>
          </div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}

export function ComplianceFooter({
  placement = "bottom",
}: {
  placement?: "sidebar" | "bottom";
}) {
  const { showcaseMode, icpRecord, mpsRecord, mpsCode, openNotice } =
    useShowcase();

  if (!hasComplianceFooter({ showcaseMode, icpRecord, mpsRecord })) {
    return null;
  }

  const mpsHref = mpsCode
    ? `https://beian.mps.gov.cn/#/query/webSearch?code=${encodeURIComponent(mpsCode)}`
    : "https://beian.mps.gov.cn/";

  const sidebar = placement === "sidebar";

  return (
    <footer
      className={sidebar ? s.sidebarFooter : s.footer}
      aria-label="站点免责声明与备案信息"
    >
      <p className={sidebar ? s.sidebarDisclaimer : s.disclaimer}>
        免责声明：本站为个人技术项目展示站（非商业运营），仅用于求职作品演示，展示内容均为站长预置合规测试素材
        {showcaseMode ? "，依据非交互式备案要求已关闭交互功能" : ""}。
      </p>
      <div className={sidebar ? s.sidebarLinks : s.links}>
        {icpRecord && (
          <a
            href="https://beian.miit.gov.cn/"
            target="_blank"
            rel="noopener noreferrer"
            className={s.filingLink}
          >
            {icpRecord}
          </a>
        )}
        {mpsRecord && (
          <a
            href={mpsHref}
            target="_blank"
            rel="noopener noreferrer"
            className={`${s.filingLink} ${s.mpsLink}`}
          >
            <img
              src={mpsBadge}
              alt=""
              aria-hidden="true"
              className={s.mpsBadge}
              width={14}
              height={16}
            />
            <span>{mpsRecord}</span>
          </a>
        )}
        {showcaseMode && (
          <button
            type="button"
            className={s.detailButton}
            onClick={() => openNotice("", undefined, "项目展示与免责声明")}
          >
            合规说明
          </button>
        )}
      </div>
    </footer>
  );
}

export function ShowcaseRouteGuard({
  action,
  children,
}: {
  action: string;
  children: React.ReactNode;
}) {
  const { showcaseMode, openNotice } = useShowcase();

  useEffect(() => {
    if (showcaseMode) {
      openNotice(action);
    }
  }, [showcaseMode, action, openNotice]);

  if (showcaseMode) {
    return <Navigate to="/" replace />;
  }
  return <>{children}</>;
}
