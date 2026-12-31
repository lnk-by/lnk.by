// The Monitored hosts page (docs/LINK_HEALTH.md): the organization's monitoring slots, the hosts its links use
// (monitored for free, on the house, or not at all), its quota with the 🎁 bonus slots, and gifts that ended.
import { useCallback, useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { api } from "../api/client";
import type { MonitoredHost, MonitoredHostsPage } from "../api/types";
import { SignInPrompt } from "../components/SignInPrompt";
import { useConfirm } from "../components/Confirm";
import { LimitNudge } from "../components/LimitNudge";
import { UpgradeOrInvite } from "../components/Upgrade";
import { BonusIcon } from "../components/BonusIcon";
import { ensureActiveOrg } from "../lib/org";
import { useSession } from "../lib/useSession";
import { fmtDateTime, fmtRelative, t } from "../lib/i18n";
import { causeText, coverageLabel, intervalText, quotaText, stateIcon, stateLabel } from "../lib/health";

function msg(e: unknown, fallback: string): string {
  return e instanceof Error ? e.message : fallback;
}

export default function Monitoring() {
  const { isLoggedIn } = useSession();
  const confirm = useConfirm();
  const [page, setPage] = useState<MonitoredHostsPage | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState<string | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      await ensureActiveOrg();
      setPage(await api.monitoredHosts());
    } catch (e) {
      setError(msg(e, t("Couldn't load the monitored hosts.")));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (isLoggedIn) void load();
    else setLoading(false);
  }, [isLoggedIn, load]);

  async function monitor(host: string) {
    setBusy(host);
    setError(null);
    try {
      setPage(await api.monitorHost(host));
    } catch (e) {
      setError(msg(e, t("Couldn't start monitoring.")));
    } finally {
      setBusy(null);
    }
  }

  async function stop(host: string) {
    const ok = await confirm({
      title: t("Stop monitoring {host}?", { host }),
      body: t("Its links are no longer checked, and visitors are no longer sent to backups when it breaks."),
      confirmLabel: t("Stop monitoring"),
      danger: true,
    });
    if (!ok) return;
    setBusy(host);
    setError(null);
    try {
      await api.unmonitorHost(host);
      await load();
    } catch (e) {
      setError(msg(e, t("Couldn't stop monitoring.")));
    } finally {
      setBusy(null);
    }
  }

  if (!isLoggedIn) {
    return (
      <>
        <div className="page-head"><h1>{t("Link monitoring")}</h1></div>
        <SignInPrompt note={t("Find out when the pages your links lead to break — and send visitors to a backup.")} />
      </>
    );
  }

  const q = page?.quota;
  return (
    <>
      <div className="page-head">
        <div>
          <h1>{t("Link monitoring")}</h1>
          <div className="sub">
            {t("We check the sites your links lead to. When one breaks you're alerted, and visitors go to the link's backup URL instead.")}
          </div>
        </div>
      </div>

      {q && (
        <div className="card health-quota" data-testid="health-quota">
          <strong>{quotaText(q)}</strong>
          {q.bonus > 0 && <BonusIcon />}
          <span className="muted"> · {t("checked {interval}", { interval: intervalText(q.intervalMinutes) })}</span>
          {(q.limit === 0 || (!q.slotFree && q.limit >= 0)) && (
            <div className="limit-nudge"><UpgradeOrInvite field="maxMonitoredHosts" /></div>
          )}
        </div>
      )}
      {error && <div className="err">{error}</div>}
      <LimitNudge error={error} />

      <div className="card">
        {loading ? (
          <div className="empty"><span className="spinner" /> {t("Loading…")}</div>
        ) : !page || page.hosts.length === 0 ? (
          <div className="empty">{t("None of your links leads to a website yet.")}</div>
        ) : (
          <div className="table-wrap">
            <table className="links">
              <thead>
                <tr><th>{t("Host")}</th><th>{t("Monitoring")}</th><th>{t("Status")}</th><th>{t("Links")}</th><th>{t("Last check")}</th><th /></tr>
              </thead>
              <tbody>
                {page.hosts.map((h) => (
                  <HostRow key={h.host} h={h} canAdd={!!q?.slotFree} busy={busy === h.host} onMonitor={monitor} onStop={stop} />
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </>
  );
}

function HostRow({ h, canAdd, busy, onMonitor, onStop }: { h: MonitoredHost; canAdd: boolean; busy: boolean; onMonitor: (host: string) => void; onStop: (host: string) => void }) {
  const monitored = h.coverage !== "";
  return (
    <tr data-testid={`host-${h.host}`}>
      <td><strong dir="ltr">{h.host}</strong></td>
      <td>
        {h.overQuota ? (
          <span className="muted" title={t("Your plan has fewer slots now; this host waits for a free one.")}>{t("Paused — over your plan's limit")}</span>
        ) : monitored ? (
          <span className={h.coverage === "own" ? "" : "health-gift"}>{coverageLabel(h.coverage)}</span>
        ) : h.stopped ? (
          <span className="warn">{t("Free monitoring stopped")}</span>
        ) : (
          <span className="muted">{t("Not monitored")}</span>
        )}
      </td>
      <td>
        {monitored ? (
          <span title={h.state === "down" ? causeText(h.cause, h.lastStatus) : undefined}>
            {stateIcon(h.state)} {stateLabel(h.state)}
          </span>
        ) : (
          <span className="muted">—</span>
        )}
      </td>
      <td>
        {h.links > 0 ? <Link to={`/?q=${encodeURIComponent(h.host)}`}>{h.links}</Link> : <span className="muted">0</span>}
        {h.broken > 0 && <span className="health-broken"> · {t("{count} broken", { count: h.broken })}</span>}
      </td>
      <td>
        {h.lastCheckedAt ? <span className="muted" title={fmtDateTime(h.lastCheckedAt)}>{fmtRelative(h.lastCheckedAt)}</span> : <span className="muted">—</span>}
      </td>
      <td style={{ textAlign: "end" }}>
        {h.slot ? (
          <button className="iconbtn danger" disabled={busy} onClick={() => onStop(h.host)}>{t("Stop monitoring")}</button>
        ) : h.coverage === "" && h.links > 0 && canAdd ? (
          <button className="btn btn-primary btn-sm" disabled={busy} onClick={() => onMonitor(h.host)}>
            {busy ? <span className="spinner" /> : t("Monitor")}
          </button>
        ) : null}
      </td>
    </tr>
  );
}
