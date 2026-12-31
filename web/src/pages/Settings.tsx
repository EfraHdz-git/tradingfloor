import { useEffect, useState } from "react";
import { Dashboard, HttpError, getJSON } from "../api";
import { RiskLimitsCard } from "../components/RiskLimits";
import { SizesCard } from "../components/Sizes";
import { TradingScheduleCard } from "../components/TradingSchedule";
import { Empty, Loading, PageHead, Section } from "../components/Section";

// Settings: the owner's trading schedule and risk limits (changed with the passkey).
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
      <PageHead title="Settings" sub="When the autopilot trades, and your limits. Each change is confirmed with your passkey." />
      {d?.policy ? (
        <div className="stack settings">
          <TradingScheduleCard d={d} />
          <SizesCard p={d.policy} />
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
