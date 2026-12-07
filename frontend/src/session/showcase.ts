import { createStore } from "zustand/vanilla";
import { authSession } from "./auth";

export const SHOWCASE_READ_ONLY_CODE = "SHOWCASE_READ_ONLY";

export const DEFAULT_SHOWCASE_NOTICE =
  "本站为个人求职项目展示站，依据非交互式备案合规要求，暂不开放注册、登录、视频发布、评论、点赞及私信等交互功能。";

export type SiteConfigPayload = {
  showcase_mode?: boolean;
  notice?: string;
  icp_record?: string;
  mps_record?: string;
  mps_code?: string;
};

export type ShowcaseState = {
  showcaseMode: boolean;
  notice: string;
  icpRecord: string;
  mpsRecord: string;
  mpsCode: string;
  loaded: boolean;
  dialogOpen: boolean;
  dialogTitle: string;
  dialogMessage: string;
  openNotice: (action?: string, message?: string, explicitTitle?: string) => void;
  closeNotice: () => void;
  applySiteConfig: (cfg: SiteConfigPayload) => void;
  resetForTest: (overrides?: Partial<ShowcaseState>) => void;
};

function readEnv(key: string): string {
  const value = (import.meta.env as Record<string, unknown>)[key];
  return typeof value === "string" ? value.trim() : "";
}

function initialState() {
  const notice = readEnv("VITE_SHOWCASE_NOTICE") || DEFAULT_SHOWCASE_NOTICE;
  return {
    showcaseMode: readEnv("VITE_SHOWCASE_MODE") === "true",
    notice,
    icpRecord: readEnv("VITE_ICP_RECORD"),
    mpsRecord: readEnv("VITE_MPS_RECORD"),
    mpsCode: readEnv("VITE_MPS_CODE"),
    loaded: false,
    dialogOpen: false,
    dialogTitle: "",
    dialogMessage: notice,
  };
}

export const showcaseStore = createStore<ShowcaseState>((set, get) => ({
  ...initialState(),
  openNotice: (action = "", message, explicitTitle) => {
    const resolved = message?.trim() || get().notice || DEFAULT_SHOWCASE_NOTICE;
    const title =
      explicitTitle?.trim() ||
      (action ? `${action}暂未开放` : "当前交互功能暂未开放");
    set({
      dialogOpen: true,
      dialogTitle: title,
      dialogMessage: resolved,
    });
  },
  closeNotice: () => set({ dialogOpen: false }),
  applySiteConfig: (cfg) => {
    const current = get();
    const showcaseMode =
      typeof cfg.showcase_mode === "boolean"
        ? cfg.showcase_mode
        : current.showcaseMode;
    const notice = cfg.notice?.trim() || current.notice || DEFAULT_SHOWCASE_NOTICE;
    if (showcaseMode && authSession.getState().token) {
      authSession.getState().clearTokens();
    }
    set({
      showcaseMode,
      notice,
      icpRecord: cfg.icp_record?.trim() || current.icpRecord,
      mpsRecord: cfg.mps_record?.trim() || current.mpsRecord,
      mpsCode: cfg.mps_code?.trim() || current.mpsCode,
      loaded: true,
    });
  },
  resetForTest: (overrides) => {
    set({
      ...initialState(),
      ...overrides,
    });
  },
}));

export function isShowcaseReadOnlyPayload(
  data: unknown,
): data is { code: string; error?: string } {
  return (
    typeof data === "object" &&
    data !== null &&
    "code" in data &&
    (data as { code?: unknown }).code === SHOWCASE_READ_ONLY_CODE
  );
}

const apiBase =
  (import.meta.env.VITE_API_BASE as string | undefined) ?? "/api";

let inflightConfig: Promise<void> | null = null;

export function loadSiteConfig(): Promise<void> {
  if (showcaseStore.getState().loaded) return Promise.resolve();
  if (inflightConfig) return inflightConfig;
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), 5000);
  inflightConfig = fetch(`${apiBase}/site/config`, {
    method: "GET",
    credentials: "same-origin",
    signal: controller.signal,
  })
    .then(async (res) => {
      if (!res.ok) return;
      const data = (await res.json()) as SiteConfigPayload;
      if (data && typeof data === "object") {
        showcaseStore.getState().applySiteConfig(data);
      }
    })
    .catch(() => {
      // Keep build-time defaults in offline/mock/unit environments.
    })
    .finally(() => {
      clearTimeout(timer);
      inflightConfig = null;
    });
  return inflightConfig;
}
