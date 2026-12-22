import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter, NavLink, Navigate, Route, Routes } from "react-router-dom";
import "./theme.css";
import DashboardPage from "./pages/Dashboard";
import LeaderboardPage from "./pages/Leaderboard";
import FloorPage from "./pages/Floor";

function Shell({ children }: { children: React.ReactNode }) {
  return (
    <>
      <header className="topbar">
        <a className="brand" href="/">
          <img src="/assets/logo.svg" alt="" />
          TradingBud
        </a>
        <nav className="nav">
          <NavLink to="/app/floor">Floor</NavLink>
          <NavLink to="/app" end>
            Dashboard
          </NavLink>
          <NavLink to="/app/leaderboard">Leaderboard</NavLink>
        </nav>
        <div className="spacer" />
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
          <Route path="/app" element={<DashboardPage />} />
          <Route path="/app/leaderboard" element={<LeaderboardPage />} />
          <Route path="/app/floor" element={<FloorPage />} />
          <Route path="*" element={<Navigate to="/app" replace />} />
        </Routes>
      </Shell>
    </BrowserRouter>
  </StrictMode>,
);
