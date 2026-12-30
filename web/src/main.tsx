import { StrictMode, useEffect, useState } from "react";
import { createRoot } from "react-dom/client";
import {
  BrowserRouter,
  NavLink,
  Navigate,
  Route,
  Routes,
} from "react-router-dom";
import "./theme.css";
import { ConfirmProvider } from "./components/Modal";
import { getJSON } from "./api";
import DashboardPage from "./pages/Dashboard";
import DevicesPage from "./pages/Devices";
import LeaderboardPage from "./pages/Leaderboard";
import RoundsPage from "./pages/Rounds";
import SettingsPage from "./pages/Settings";
import TrendlinesPage from "./pages/Trendlines";

type Me = { signed_in: boolean; owner: boolean };

// short: the bottom tab bar's label on phones (six tabs share the width).
const sections: { to: string; label: string; short?: string; end: boolean; group: string }[] = [
  { to: "/app", label: "Dashboard", short: "Home", end: true, group: "Trading" },
  { to: "/app/rounds", label: "Rounds", end: false, group: "Trading" },
  { to: "/app/leaderboard", label: "Leaderboard", short: "Leaders", end: false, group: "Trading" },
  { to: "/app/trendlines", label: "Trend lines", short: "Lines", end: false, group: "Trading" },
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

function BottomNav() {
  return (
    <nav className="bottom-nav" aria-label="Sections">
      {sections.map((x) => (
        <NavLink key={x.to} to={x.to} end={x.end}>
          <span>{x.short ?? x.label}</span>
        </NavLink>
      ))}
    </nav>
  );
}

function Shell({ children }: { children: React.ReactNode }) {
  const me = useMe();
  return (
    <div className="shell">
      <Sidebar me={me} />
      <MobileBar me={me} />
      <div className="content">{children}</div>
      <BottomNav />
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
            <Route path="/app/trendlines" element={<TrendlinesPage />} />
            <Route path="*" element={<Navigate to="/app" replace />} />
          </Routes>
        </Shell>
      </ConfirmProvider>
    </BrowserRouter>
  </StrictMode>,
);
