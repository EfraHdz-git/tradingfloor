import { StrictMode, useEffect, useState } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter, NavLink, Navigate, Route, Routes } from "react-router-dom";
import "./theme.css";
import { getJSON } from "./api";
import DashboardPage from "./pages/Dashboard";
import DevicesPage from "./pages/Devices";
import LeaderboardPage from "./pages/Leaderboard";

type Me = { signed_in: boolean; owner: boolean };

// Sidebar: the brand, the sections and who is signed in. Text only.
function Sidebar() {
  const [me, setMe] = useState<Me | null>(null);
  useEffect(() => {
    getJSON<Me>("/api/app/me")
      .then(setMe)
      .catch(() => setMe({ signed_in: false, owner: false }));
  }, []);
  return (
    <aside className="sidebar">
      <a className="brand" href="/app">
        <img src="/assets/logo.svg" alt="" />
        <span className="wordmark">
          TradingFloor
          <small>AI trading teams</small>
        </span>
      </a>
      <nav className="side-nav">
        <div className="side-label">Trading</div>
        <NavLink to="/app" end>
          Dashboard
        </NavLink>
        <NavLink to="/app/leaderboard">Leaderboard</NavLink>
        <div className="side-label">Account</div>
        <NavLink to="/app/devices">Devices</NavLink>
      </nav>
      <div className="side-foot">
        {me === null ? null : me.signed_in ? (
          <>
            <div className="who">{me.owner ? "Signed in as owner" : "Signed in"}</div>
            <div className="faint">Passkey session</div>
          </>
        ) : (
          <a href={`/signin?next=${encodeURIComponent(window.location.pathname)}`}>Sign in</a>
        )}
      </div>
    </aside>
  );
}

function Shell({ children }: { children: React.ReactNode }) {
  return (
    <div className="shell">
      <Sidebar />
      <div className="content">{children}</div>
    </div>
  );
}

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <BrowserRouter>
      <Shell>
        <Routes>
          <Route path="/" element={<Navigate to="/app" replace />} />
          <Route path="/app" element={<DashboardPage />} />
          <Route path="/app/leaderboard" element={<LeaderboardPage />} />
          <Route path="/app/devices" element={<DevicesPage />} />
          <Route path="*" element={<Navigate to="/app" replace />} />
        </Routes>
      </Shell>
    </BrowserRouter>
  </StrictMode>,
);
