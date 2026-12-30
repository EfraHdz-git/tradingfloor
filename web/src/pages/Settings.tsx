import { useEffect, useState } from "react";
import { Dashboard, HttpError, getJSON } from "../api";
import { RiskLimitsCard } from "../components/RiskLimits";
import { Empty, Loading, PageHead, Section } from "../components/Section";

// Settings: the owner's risk limits (changed with the passkey).
export default function SettingsPage() {
  const [d, setD] = useState<Dashboard | null>(null);
  const [err, setErr] = useState<number | null>(null);
  useEffect(() => {
    getJSON<Dashboard>("/api/app/dashboard")
      .then(setD)
      .catch((e) => setErr(e instanceof HttpError ? e.status : 0));
  }, []);
  return (
    <main className="page">
      <PageHead title="Settings" sub="Your trading limits. Each change is confirmed with your passkey." />
      {d?.policy ? (
        <div className="grid main">
          <RiskLimitsCard p={d.policy} />
        </div>
      ) : (
        <Section title="Risk limits">
          {err === 401 || err === 403 ? (
            <>
              <Empty hint="Only the account owner can change the limits.">Available after sign-in.</Empty>
              <div className="actions">
                <a className="btn" href="/signin?next=/app/settings">
                  Sign in with passkey
                </a>
              </div>
            </>
          ) : err !== null ? (
            <Empty>Couldn't load the settings.</Empty>
          ) : (
            <Loading />
          )}
        </Section>
      )}
    </main>
  );
}
