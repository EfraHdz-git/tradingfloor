import { StrictMode, useEffect, useState } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter, NavLink, Navigate, Route, Routes } from "react-router-dom";
import "./theme.css";
import { getJSON } from "./api";
import DashboardPage from "./pages/Dashboard";
import LeaderboardPage from "./pages/Leaderboard";

// Session: who is signed in, as plain text on the right of the top bar.
function Session() {
  const [me, setMe] = useState<{ signed_in: boolean; owner: boolean } | null>(null);
  useEffect(() => {
    getJSON<{ signed_in: boolean; owner: boolean }>("/api/app/me")
      .then(setMe)
      .catch(() => setMe({ signed_in: false, owner: false }));
  }, []);
  if (!me) return null;
  if (!me.signed_in)
    return (
      <a className="who" href={`/signin?next=${encodeURIComponent(window.location.pathname)}`}>
        Sign in
      </a>
    );
  return (
    <span className="who">
      {me.owner ? "Signed in as owner" : "Signed in"}
      <span style={{ margin: "0 8px" }}>·</span>
      <a href="/devices">Devices</a>
    </span>
  );
}

function Shell({ children }: { children: React.ReactNode }) {
  return (
    <>
      <header className="topbar">
        <a className="brand" href="/">
          <img src="/assets/logo.svg" alt="" />
          TradingFloor
        </a>
        <nav className="nav">
          <NavLink to="/app" end>
            Dashboard
          </NavLink>
          <NavLink to="/app/leaderboard">Leaderboard</NavLink>
        </nav>
        <div className="spacer" />
        <Session />
      </header>
      {children}
    </>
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
          <Route path="*" element={<Navigate to="/app" replace />} />
        </Routes>
      </Shell>
    </BrowserRouter>
  </StrictMode>,
);
