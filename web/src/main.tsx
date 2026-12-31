import { StrictMode, Suspense, lazy, useCallback, useEffect, useState } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter, NavLink, Navigate, Route, Routes, useLocation } from "react-router-dom";
import "./theme.css";
import { ConfirmProvider, Modal } from "./components/Modal";
import { getJSON } from "./api";
import DashboardPage from "./pages/Dashboard";
import DevicesPage from "./pages/Devices";
import LeaderboardPage from "./pages/Leaderboard";
import RoundsPage from "./pages/Rounds";
import SettingsPage from "./pages/Settings";
// The trend lines page carries the charting library: loaded when opened.
const TrendlinesPage = lazy(() => import("./pages/Trendlines"));

type Me = { signed_in: boolean; owner: boolean };

// short: the bottom tab bar's label on phones; tab: one of its three tabs
// (the rest open from More).
const sections: { to: string; label: string; short?: string; tab?: boolean; end: boolean; group: string }[] = [
  { to: "/app", label: "Dashboard", short: "Home", tab: true, end: true, group: "Trading" },
  { to: "/app/rounds", label: "Rounds", tab: true, end: false, group: "Trading" },
  { to: "/app/leaderboard", label: "Leaderboard", short: "Leaders", end: false, group: "Trading" },
  { to: "/app/trendlines", label: "Trend lines", short: "Lines", tab: true, end: false, group: "Trading" },
  { to: "/app/devices", label: "Devices", end: false, group: "Account" },
  { to: "/app/settings", label: "Settings", end: false, group: "Account" },
];

function useMe() {
  const [me, setMe] = useState<Me | null>(null);
  useEffect(() => {
    getJSON<Me>("/api/app/me")
      .then(setMe)
      .catch(() => setMe({ signed_in: false, owner: false }));
  }, []);
  return me;
}

function Brand({ tagline = true }: { tagline?: boolean }) {
  return (
    <a className="brand" href="/app">
      <img src="/assets/logo.svg" alt="" />
      <span className="wordmark">
        TradingFloor
        {tagline && <small>AI trading teams</small>}
      </span>
    </a>
  );
}

function SignIn() {
  return (
    <a href={`/signin?next=${encodeURIComponent(window.location.pathname)}`}>
      Sign in
    </a>
  );
}

// Desktop and landscape tablets: the sidebar with the sections and the session.
function Sidebar({ me }: { me: Me | null }) {
  return (
    <aside className="sidebar">
      <Brand />
      <nav className="side-nav">
        {["Trading", "Account"].map((g) => (
          <div key={g} className="side-group">
            <div className="side-label">{g}</div>
            {sections
              .filter((x) => x.group === g)
              .map((x) => (
                <NavLink key={x.to} to={x.to} end={x.end}>
                  {x.label}
                </NavLink>
              ))}
          </div>
        ))}
      </nav>
      <div className="side-foot">
        {me === null ? null : me.signed_in ? (
          <>
            <div className="who">
              {me.owner ? "Signed in as owner" : "Signed in"}
            </div>
            <div className="faint">Passkey session</div>
          </>
        ) : (
          <SignIn />
        )}
      </div>
    </aside>
  );
}

// Phones and portrait tablets: a slim top bar and a bottom tab bar, like a
// native app (no hamburger menu).
function MobileBar({ me }: { me: Me | null }) {
  return (
    <header className="mobile-bar">
      <Brand tagline={false} />
      <span className="mobile-who">
        {me === null ? null : me.signed_in ? (
          me.owner ? (
            "Owner"
          ) : (
            "Signed in"
          )
        ) : (
          <SignIn />
        )}
      </span>
    </header>
  );
}

// Phones: three tabs and More, which opens a drawer with the other sections.
function BottomNav({ me }: { me: Me | null }) {
  const [open, setOpen] = useState(false);
  const close = useCallback(() => setOpen(false), []);
  const loc = useLocation();
  const rest = sections.filter((x) => !x.tab);
  const inRest = rest.some((x) => loc.pathname === x.to || loc.pathname.startsWith(x.to + "/"));
  useEffect(() => setOpen(false), [loc.pathname]);
  return (
    <>
      <nav className="bottom-nav" aria-label="Sections">
        {sections
          .filter((x) => x.tab)
          .map((x) => (
            <NavLink key={x.to} to={x.to} end={x.end}>
              <span>{x.short ?? x.label}</span>
            </NavLink>
          ))}
        <button className={`more-tab${inRest || open ? " active" : ""}`} aria-haspopup="dialog" aria-expanded={open} onClick={() => setOpen(true)}>
          <span>
            <svg width="18" height="18" viewBox="0 0 24 24" aria-hidden="true">
              <circle cx="5" cy="12" r="2" fill="currentColor" />
              <circle cx="12" cy="12" r="2" fill="currentColor" />
              <circle cx="19" cy="12" r="2" fill="currentColor" />
            </svg>
            More
          </span>
        </button>
      </nav>
      {open && (
        <Modal title="More" onClose={close}>
          <nav className="drawer-nav" aria-label="More sections">
            {rest.map((x) => (
              <NavLink key={x.to} to={x.to} end={x.end} onClick={close}>
                {x.label}
              </NavLink>
            ))}
          </nav>
          <div className="drawer-foot">{me === null ? null : me.signed_in ? (me.owner ? "Signed in as owner · passkey session" : "Signed in") : <SignIn />}</div>
        </Modal>
      )}
    </>
  );
}

function Shell({ children }: { children: React.ReactNode }) {
  const me = useMe();
  return (
    <div className="shell">
      <Sidebar me={me} />
      <MobileBar me={me} />
      <div className="content">{children}</div>
      <BottomNav me={me} />
    </div>
  );
}

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <BrowserRouter>
      <ConfirmProvider>
        <Shell>
          <Routes>
            <Route path="/" element={<Navigate to="/app" replace />} />
            <Route path="/app" element={<DashboardPage />} />
            <Route path="/app/leaderboard" element={<LeaderboardPage />} />
            <Route path="/app/rounds" element={<RoundsPage />} />
            <Route path="/app/rounds/:id" element={<RoundsPage />} />
            <Route path="/app/devices" element={<DevicesPage />} />
            <Route path="/app/settings" element={<SettingsPage />} />
            <Route path="/app/trendlines" element={<Suspense fallback={null}><TrendlinesPage /></Suspense>} />
            <Route path="*" element={<Navigate to="/app" replace />} />
          </Routes>
        </Shell>
      </ConfirmProvider>
    </BrowserRouter>
  </StrictMode>,
);
