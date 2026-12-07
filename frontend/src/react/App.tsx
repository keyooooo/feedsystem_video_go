import {
  Link,
  Routes,
  Route,
  Navigate,
  useLocation,
  useNavigate,
} from "react-router-dom";
import {
  Avatar,
  useIdentity,
  useLoad,
  useMedia,
  useSession,
  Notices,
} from "./ui";
import { lazy, Suspense, useEffect, type ReactNode } from "react";
import { loadSiteConfig } from "../session/showcase";
import {
  ComplianceFooter,
  hasComplianceFooter,
  ShowcaseNoticeDialog,
  ShowcaseRouteGuard,
  useShowcase,
} from "./ShowcaseCompliance";
import {
  Play,
  Flame,
  ListOrdered,
  Plus,
  MessageCircle,
  UserRound,
  Search,
} from "lucide-react";
import { findById } from "../api/account";
import { Brand, brandName } from "./Brand";
import { NotificationButton } from "./NotificationButton";
import s from "./App.module.css";

const ReportStatusPage = lazy(() => import("./ReportStatusPage"));
const ModerationPage = lazy(() => import("./ModerationPage"));
const UploadPage = lazy(() => import("./UploadPage"));
const ProfilePage = lazy(() =>
  import("./SocialPages").then((m) => ({ default: m.ProfilePage })),
);
const MessagesPage = lazy(() =>
  import("./SocialPages").then((m) => ({ default: m.MessagesPage })),
);
const FeedPage = lazy(() =>
  import("./VideoPages").then((m) => ({ default: m.FeedPage })),
);
const DetailPage = lazy(() =>
  import("./VideoPages").then((m) => ({ default: m.DetailPage })),
);
const AuthPage = lazy(() =>
  import("./AccountPages").then((m) => ({ default: m.AuthPage })),
);
const Settings = lazy(() =>
  import("./AccountPages").then((m) => ({ default: m.Settings })),
);
const destinations = [
  { Icon: Play, url: "/", label: "推荐" },
  { Icon: Flame, url: "/?feed=hot", label: "热榜" },
  { Icon: ListOrdered, url: "/hot", label: "榜单" },
  { Icon: UserRound, url: "/?feed=following", label: "关注" },
] as const;
function Protected({ children }: { children: ReactNode }) {
  const session = useSession(),
    location = useLocation();
  return session.token ? (
    children
  ) : (
    <Navigate
      to={
        "/account?redirect=" +
        encodeURIComponent(location.pathname + location.search)
      }
      replace
    />
  );
}
export default function App() {
  const navigate = useNavigate(),
    session = useSession(),
    location = useLocation(),
    identity = useIdentity(),
    showcase = useShowcase();
  useEffect(() => {
    void loadSiteConfig();
  }, []);
  const hasFooter = hasComplianceFooter(showcase);
  const desktopSidebar = useMedia("(min-width: 1200px)");
  const hasBottomFooter = hasFooter && !desktopSidebar;
  const query = new URLSearchParams(location.search);
  const home = location.pathname === "/";
  const following = home && query.get("feed") === "following";
  const hot = home && query.get("feed") === "hot";
  const activeDestination = home
    ? following
      ? "/?feed=following"
      : hot
        ? "/?feed=hot"
        : "/"
    : location.pathname;
  const accountId = identity?.account_id;
  const account = useLoad(
    `header-account:${accountId ?? ""}:${session.revision}`,
    () => (accountId ? findById(accountId) : Promise.resolve(null)),
  );
  const signIn =
    "/account?redirect=" +
    encodeURIComponent(location.pathname + location.search);
  return (
    <div
      className={s.shell}
      data-has-bottom-footer={hasBottomFooter ? "true" : undefined}
    >
      <aside className={s.sidebar}>
        <Link className={s.brand} to="/" aria-label={brandName}>
          <Brand />
        </Link>
        <nav className={s.nav} aria-label="主导航">
          {destinations.map(({ Icon, url, label }) => (
            <Link
              key={url}
              to={url}
              aria-label={label}
              aria-current={activeDestination === url ? "page" : undefined}
              onClick={
                showcase.showcaseMode && url === "/?feed=following"
                  ? (e) => {
                      e.preventDefault();
                      showcase.openNotice("关注动态");
                    }
                  : undefined
              }
            >
              <Icon aria-hidden="true" />
              <span>{label}</span>
            </Link>
          ))}
        </nav>
        {desktopSidebar && <ComplianceFooter placement="sidebar" />}
      </aside>
      <main className={s.main}>
        <header className={s.header}>
          <Link
            className={`${s.brand} ${s.mobileBrand}`}
            to="/"
            aria-label={brandName}
          >
            <Brand />
          </Link>
          <form
            className={s.search}
            onSubmit={(e) => {
              e.preventDefault();
              const keyword = String(
                new FormData(e.currentTarget).get("q") ?? "",
              ).trim();
              const params = new URLSearchParams();
              if (following) params.set("feed", "following");
              if (hot) params.set("feed", "hot");
              if (keyword) params.set("q", keyword);
              navigate({ pathname: "/", search: params.toString() });
            }}
          >
            <input
              key={location.key}
              name="q"
              type="search"
              defaultValue={home ? (query.get("q") ?? "") : ""}
              aria-label="搜索已加载的视频"
              placeholder="搜索"
            />
            <button aria-label="搜索">
              <Search size={18} aria-hidden="true" /> <span>搜索</span>
            </button>
          </form>
          <div className={s.headerActions}>
            <NotificationButton signIn={signIn} />
            <Link
              to="/messages"
              className={s.headerAction}
              aria-label="消息"
              onClick={
                showcase.showcaseMode
                  ? (e) => {
                      e.preventDefault();
                      showcase.openNotice("私信消息");
                    }
                  : undefined
              }
            >
              <MessageCircle size={20} aria-hidden="true" />
              <span>消息</span>
            </Link>
            <Link
              to="/video"
              className={s.publishLink}
              aria-label="发布"
              onClick={
                showcase.showcaseMode
                  ? (e) => {
                      e.preventDefault();
                      showcase.openNotice("视频发布");
                    }
                  : undefined
              }
            >
              <Plus size={18} aria-hidden="true" />
              <span>发布</span>
            </Link>
            {session.token && !showcase.showcaseMode ? (
              <Link to="/account" className={s.accountLink} aria-label="我的">
                <Avatar
                  name={account.data?.username ?? identity?.username ?? "我"}
                  url={account.data?.avatar_url}
                />
              </Link>
            ) : (
              <Link
                to={signIn}
                className={s.signInLink}
                onClick={
                  showcase.showcaseMode
                    ? (e) => {
                        e.preventDefault();
                        showcase.openNotice("账号登录与注册");
                      }
                    : undefined
                }
              >
                登录
              </Link>
            )}
          </div>
        </header>
        <div
          className={
            home || /^\/video\/[^/]+$/.test(location.pathname)
              ? `${s.content} ${s.homeContent}`
              : s.content
          }
        >
          <Suspense
            fallback={
              <div
                className={s.skeleton}
                role="status"
                aria-label="正在加载页面"
              />
            }
          >
            <Routes>
              <Route
                path="/video"
                element={
                  <ShowcaseRouteGuard action="视频发布">
                    <Protected>
                      <UploadPage />
                    </Protected>
                  </ShowcaseRouteGuard>
                }
              />
              <Route
                path="/"
                element={
                  following ? (
                    <ShowcaseRouteGuard action="关注动态">
                      <Protected>
                        <FeedPage />
                      </Protected>
                    </ShowcaseRouteGuard>
                  ) : (
                    <FeedPage />
                  )
                }
              />
              <Route path="/feed" element={<Navigate to="/" replace />} />
              <Route
                path="/reports/:id"
                element={
                  <ShowcaseRouteGuard action="举报记录">
                    <Protected>
                      <ReportStatusPage key={accountId} />
                    </Protected>
                  </ShowcaseRouteGuard>
                }
              />
              <Route
                path="/moderation"
                element={
                  <ShowcaseRouteGuard action="审核管理台">
                    <Protected>
                      <ModerationPage key={accountId} />
                    </Protected>
                  </ShowcaseRouteGuard>
                }
              />
              <Route path="/hot" element={<FeedPage key="ranking" ranking />} />
              <Route path="/video/:id" element={<DetailPage />} />
              <Route
                path="/account"
                element={
                  <ShowcaseRouteGuard action="账号登录与注册">
                    {session.token ? (
                      <ProfilePage key="own" own />
                    ) : (
                      <AuthPage />
                    )}
                  </ShowcaseRouteGuard>
                }
              />
              <Route path="/u/:id" element={<ProfilePage key="public" />} />
              <Route
                path="/messages/:peerId?"
                element={
                  <ShowcaseRouteGuard action="私信消息">
                    <Protected>
                      <MessagesPage />
                    </Protected>
                  </ShowcaseRouteGuard>
                }
              />
              <Route
                path="/account/register"
                element={
                  <ShowcaseRouteGuard action="账号注册">
                    <AuthPage register />
                  </ShowcaseRouteGuard>
                }
              />
              <Route
                path="/account/change-password"
                element={
                  <ShowcaseRouteGuard action="修改密码">
                    <AuthPage password />
                  </ShowcaseRouteGuard>
                }
              />
              <Route
                path="/settings"
                element={
                  <ShowcaseRouteGuard action="个人资料编辑">
                    <Protected>
                      <Settings />
                    </Protected>
                  </ShowcaseRouteGuard>
                }
              />
              <Route
                path="*"
                element={
                  <>
                    <p className={s.eyebrow}>404</p>
                    <h1>这个页面暂时找不到</h1>
                    <Link to="/">返回推荐</Link>
                  </>
                }
              />
            </Routes>
          </Suspense>
        </div>
        {!desktopSidebar && <ComplianceFooter placement="bottom" />}
      </main>
      <ShowcaseNoticeDialog />
      <Notices />
    </div>
  );
}
