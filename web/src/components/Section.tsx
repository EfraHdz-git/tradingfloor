import type { ReactNode } from "react";

// PageHead: a page's title, one line on what it shows, and plain-text status
// on the right.
export function PageHead({ title, sub, meta }: { title: string; sub?: ReactNode; meta?: ReactNode }) {
  return (
    <div className="page-head">
      <div>
        <h1>{title}</h1>
        {sub && <div className="page-sub">{sub}</div>}
      </div>
      {meta && <div className="page-meta">{meta}</div>}
    </div>
  );
}

// Section: the one frame every block uses, so a page looks the same whether
// it is full, empty, loading or locked.
export function Section({ title, meta, children, flush }: { title: string; meta?: ReactNode; children: ReactNode; flush?: boolean }) {
  return (
    <section className="section">
      <div className="section-head">
        <h2>{title}</h2>
        {meta && <span className="meta">{meta}</span>}
      </div>
      <div className={`section-body${flush ? " flush" : ""}`}>{children}</div>
    </section>
  );
}

// Empty: what a section says when it has nothing to show.
export function Empty({ children, hint }: { children: ReactNode; hint?: ReactNode }) {
  return (
    <div className="empty">
      {children}
      {hint && <span className="hint">{hint}</span>}
    </div>
  );
}

// Placeholder lines while a section loads.
export function Loading() {
  return (
    <div aria-busy="true">
      <div className="skeleton w60" />
      <div className="skeleton w80" />
      <div className="skeleton w40" />
    </div>
  );
}

// A figure: label, value and a line under it.
export function Stat({ label, value, sub, tone, large }: { label: string; value: ReactNode; sub?: ReactNode; tone?: "up" | "down" | number; large?: boolean }) {
  // a number picks its own colour: green above zero, red below, plain at zero
  if (typeof tone === "number") tone = tone > 0 ? "up" : tone < 0 ? "down" : undefined;
  return (
    <div>
      <div className="label">{label}</div>
      <div className={`value${large ? " lg" : ""}${tone ? " " + tone : ""}`}>{value}</div>
      {sub && <div className="sub">{sub}</div>}
    </div>
  );
}
