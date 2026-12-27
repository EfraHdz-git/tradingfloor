import { useEffect, useRef, useState } from "react";
import { HttpError, getJSON } from "../api";
import { Empty, Loading, PageHead, Section } from "../components/Section";

type Passkey = { device: string; created_at: string; last_used_at?: string };
type Link = { code: string; expires_at: string; url: string; link: string; qr: string[] };

// Devices: the passkeys on this account, and adding another device with a
// one-time code (drawn as a QR code from the server's 0/1 rows).
export default function DevicesPage() {
  const [keys, setKeys] = useState<Passkey[] | null>(null);
  const [status, setStatus] = useState<"loading" | "signin" | "error" | "ok">("loading");
  const [link, setLink] = useState<Link | null>(null);
  const [err, setErr] = useState("");

  useEffect(() => {
    getJSON<{ passkeys: Passkey[] | null }>("/api/devices")
      .then((d) => {
        setKeys(d.passkeys ?? []);
        setStatus("ok");
      })
      .catch((e) => setStatus(e instanceof HttpError && e.status === 401 ? "signin" : "error"));
  }, []);

  async function addDevice() {
    setErr("");
    try {
      const r = await fetch("/api/devices/link", {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: "{}",
      });
      const data = await r.json().catch(() => ({}));
      if (!r.ok) throw new Error(data.error || `HTTP ${r.status}`);
      setLink(data as Link);
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e));
    }
  }

  const sub = "The passkeys that can sign in to your account and approve requests.";
  if (status !== "ok" || !keys) {
    return (
      <main className="page">
        <PageHead title="Devices" sub={sub} meta={status === "signin" ? "Signed out" : status === "error" ? "Unavailable" : "Loading"} />
        <div className="grid main">
          <Section title="Your devices">
            {status === "signin" ? (
              <>
                <Empty hint="Sign in to see and add devices.">Available after sign-in.</Empty>
                <div className="actions">
                  <a className="btn" href="/signin?next=/app/devices">
                    Sign in with passkey
                  </a>
                </div>
              </>
            ) : status === "error" ? (
              <Empty hint="Reload the page to try again.">Couldn't load your devices.</Empty>
            ) : (
              <Loading />
            )}
          </Section>
          <Section title="Add a device">
            <Empty hint="Create a one-time code here, then use it on the new device.">Available after sign-in.</Empty>
          </Section>
        </div>
      </main>
    );
  }

  return (
    <main className="page">
      <PageHead title="Devices" sub={sub} meta={`${keys.length} ${keys.length === 1 ? "passkey" : "passkeys"}`} />
      <div className="grid main">
        <Section title="Your devices" meta={`${keys.length} active`} flush>
          {keys.length === 0 ? (
            <div className="section-body">
              <Empty>No passkeys yet.</Empty>
            </div>
          ) : (
            <table className="table compact">
              <thead>
                <tr>
                  <th>Device</th>
                  <th>Added</th>
                  <th>Last used</th>
                </tr>
              </thead>
              <tbody>
                {keys.map((k, i) => (
                  <tr key={i}>
                    <td>{k.device || "Unnamed device"}</td>
                    <td className="num muted">{new Date(k.created_at).toLocaleDateString()}</td>
                    <td className="num muted">{k.last_used_at ? new Date(k.last_used_at).toLocaleString() : "Never"}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </Section>
        <Section title="Add a device" meta={link ? "Code valid 10 minutes, once" : undefined}>
          {!link ? (
            <>
              <div className="muted">
                To use TradingFloor on another device, for example your phone, create a one-time code here and open it on that
                device. It gets its own passkey.
              </div>
              <div className="actions">
                <button className="btn" onClick={addDevice}>
                  Create a code
                </button>
              </div>
            </>
          ) : (
            <>
              <div className="muted">Scan this with the other device's camera:</div>
              <QR rows={link.qr} />
              <div className="muted">
                Or open <span className="mono">{link.url}</span> there and enter:
              </div>
              <div className="code-big">{link.code}</div>
              <div className="actions">
                <button className="btn secondary" onClick={addDevice}>
                  New code
                </button>
              </div>
            </>
          )}
          {err && <div className="err">{err}</div>}
        </Section>
      </div>
    </main>
  );
}

function QR({ rows }: { rows: string[] }) {
  const ref = useRef<HTMLCanvasElement>(null);
  useEffect(() => {
    const cv = ref.current;
    const g = cv?.getContext("2d");
    if (!cv || !g || rows.length === 0) return;
    const n = rows.length;
    const cell = Math.floor(cv.width / n);
    const off = Math.floor((cv.width - cell * n) / 2);
    g.fillStyle = "#fff";
    g.fillRect(0, 0, cv.width, cv.height);
    g.fillStyle = "#000";
    rows.forEach((row, y) => {
      for (let x = 0; x < row.length; x++) if (row[x] === "1") g.fillRect(off + x * cell, off + y * cell, cell, cell);
    });
  }, [rows]);
  return <canvas ref={ref} className="qr" width={232} height={232} />;
}
