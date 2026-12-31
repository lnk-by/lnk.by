// The link editor's monitoring section (docs/LINK_HEALTH.md): whether the link's site is monitored (own slot, a
// free gift 🎁, on the house), its current health, the backup URLs visitors go to while it is down, and the
// "temporarily unavailable" page switch. Saved on its own (its own button), like the link preview.
import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { api } from "../api/client";
import type { LinkHealth } from "../api/types";
import { fmtDateTime, fmtRelative, t } from "../lib/i18n";
import { MAX_BACKUPS, backupError, causeText, cleanBackups, intervalText, monitorChoice, stateIcon, stateLabel } from "../lib/health";
import { LimitNudge } from "./LimitNudge";
import { UpgradeOrInvite } from "./Upgrade";

export function LinkHealthEditor({ linkKey, target, onSaved }: { linkKey: string; target: string; onSaved?: (h: LinkHealth) => void }) {
  const [health, setHealth] = useState<LinkHealth | null>(null);
  const [monitor, setMonitor] = useState(false);
  const [backups, setBackups] = useState<string[]>([]);
  const [unavailablePage, setUnavailablePage] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [saved, setSaved] = useState(false);

  const apply = (h: LinkHealth) => {
    setHealth(h);
    setMonitor(h.status.monitored);
    setBackups(h.settings.backups.length ? h.settings.backups : []);
    setUnavailablePage(h.settings.unavailablePage);
  };

  useEffect(() => {
    let live = true;
    api
      .linkHealth(linkKey)
      .then((h) => live && apply(h))
      .catch((e) => live && setError(e instanceof Error ? e.message : t("Couldn't load the link's monitoring.")));
    return () => {
      live = false;
    };
  }, [linkKey]);

  if (!health) return error ? <div className="err">{error}</div> : null;

  const choice = monitorChoice(health.coverageInfo);
  if (choice.kind === "none") return null; // a page, a router, a private address: nothing to monitor
  const st = health.status;
  const host = health.coverageInfo.host;
  const problems = backups.map(backupError);
  const invalid = problems.some(Boolean);
  const dirty =
    monitor !== st.monitored ||
    unavailablePage !== health.settings.unavailablePage ||
    cleanBackups(backups, target).join("\n") !== health.settings.backups.join("\n");

  async function save() {
    setBusy(true);
    setError(null);
    setSaved(false);
    try {
      const h = await api.setLinkHealth(linkKey, { monitor: monitor && !st.monitored, backups: cleanBackups(backups, target), unavailablePage });
      apply(h);
      setSaved(true);
      onSaved?.(h);
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't save the monitoring settings."));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="lh-editor" data-testid="link-health">
      <h3 className="edit-subhead">{t("Monitoring and backup")}</h3>

      {choice.kind === "covered" ? (
        <div className={"lh-covered" + (choice.coverage === "own" ? "" : " lh-gift")} data-testid="lh-coverage">
          {choice.coverage === "own" ? (
            <>✅ {t("{host} is monitored", { host })}</>
          ) : (
            <>
              <span className="lh-gift-icon" aria-hidden="true">🎁</span> {t("{host} is monitored for free — on us", { host })}
            </>
          )}
          <span className="muted"> · {t("checked {interval}", { interval: intervalText(health.coverageInfo.quota.intervalMinutes) })}</span>
        </div>
      ) : choice.kind === "slot" ? (
        <label className="lp-check">
          <input type="checkbox" checked={monitor} onChange={(e) => setMonitor(e.target.checked)} />{" "}
          {t("Monitor {host} and alert me when this link breaks", { host })}
          <span className="muted"> ({t("{used} of {limit} monitored hosts", { used: health.coverageInfo.quota.used, limit: health.coverageInfo.quota.limit })})</span>
        </label>
      ) : choice.kind === "overQuota" ? (
        <div className="muted">{t("{host} is paused: your plan has fewer monitored hosts now.", { host })} <Link to="/monitoring">{t("Manage monitored hosts")}</Link></div>
      ) : (
        <div className="lh-locked">
          <span className="muted">
            {health.coverageInfo.entitled
              ? t("Every monitored host of your plan is taken — upgrade or invite a friend to monitor {host} too.", { host })
              : t("Monitor {host} and get alerted when this link breaks — on paid plans, or with a friend you invite.", { host })}
          </span>
          <div className="limit-nudge"><UpgradeOrInvite field="maxMonitoredHosts" /></div>
        </div>
      )}

      {st.monitored && (
        <div className={"lh-status lh-" + st.status} data-testid="lh-status">
          {stateIcon(st.status)} <strong>{stateLabel(st.status)}</strong>
          {st.status !== "up" && st.cause && <span> — {causeText(st.cause, st.lastStatus)}</span>}
          {st.lastCheckedAt && (
            <span className="muted" title={fmtDateTime(st.lastCheckedAt)}> · {t("checked {when}", { when: fmtRelative(st.lastCheckedAt) })}</span>
          )}
          {st.failover != null && (
            <div className="lh-failover">
              {st.failover === "" ? t("Visitors see a “temporarily unavailable” page.") : t("Visitors go to {url}", { url: st.failover })}
            </div>
          )}
        </div>
      )}

      <div className="lh-backups">
        <div className="lp-label">{t("Backup URLs")}</div>
        <div className="sched-hint">{t("While the destination is broken, visitors go to the first working backup.")}</div>
        {backups.map((b, i) => (
          <div className="lh-backup-row" key={i}>
            <input
              type="url"
              dir="ltr"
              aria-label={t("Backup URL {n}", { n: i + 1 })}
              placeholder="https://"
              value={b}
              onChange={(e) => setBackups(backups.map((x, j) => (j === i ? e.target.value : x)))}
            />
            <button type="button" className="iconbtn" aria-label={t("Remove backup URL")} onClick={() => setBackups(backups.filter((_, j) => j !== i))}>✕</button>
            {problems[i] && <div className="err lh-backup-err">{problems[i]}</div>}
          </div>
        ))}
        {backups.length < MAX_BACKUPS && (
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => setBackups([...backups, ""])}>+ {t("Add backup URL")}</button>
        )}
        <label className="lp-check">
          <input type="checkbox" checked={unavailablePage} onChange={(e) => setUnavailablePage(e.target.checked)} />{" "}
          {t("When no backup works, show a “temporarily unavailable” page instead of the broken site")}
        </label>
        {!st.monitored && (backups.length > 0 || unavailablePage) && choice.kind !== "slot" && (
          <div className="sched-hint">{t("Backups are used only while the site is monitored.")}</div>
        )}
      </div>

      {error && <div className="err">{error}</div>}
      <LimitNudge error={error} />
      <div className="lp-row">
        {saved && !dirty && <span className="muted">{t("Saved")}</span>}
        <button type="button" className="btn btn-sm" disabled={busy || !dirty || invalid} onClick={() => void save()}>
          {busy ? <span className="spinner" /> : t("Save monitoring")}
        </button>
      </div>
    </div>
  );
}

/** How a just-typed target would be monitored (the create form): `monitor` is what to do after creating. */
export interface CreateMonitoring {
  host: string;
  monitor: boolean; // take a slot for the host once the link exists
}

// MonitorOnCreate is the create form's monitoring line: it looks the target's host up (debounced) and shows
// that it is monitored already (🎁 when for free), a checkbox when a slot is free, or upgrade / invite when not.
export function MonitorOnCreate({ target, value, onChange }: { target: string; value: CreateMonitoring | null; onChange: (v: CreateMonitoring | null) => void }) {
  const [info, setInfo] = useState<LinkHealth["coverageInfo"] | null>(null);
  useEffect(() => {
    const v = target.trim();
    if (!/^https?:\/\/[^/\s]+/i.test(v)) {
      setInfo(null);
      return;
    }
    let live = true;
    const timer = setTimeout(() => {
      api
        .monitoringCoverage(v)
        .then((c) => live && setInfo(c))
        .catch(() => live && setInfo(null));
    }, 400);
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [target]);

  const choice = monitorChoice(info);
  const host = info?.host ?? "";
  // a checkbox for another host doesn't carry over
  useEffect(() => {
    if (value && (choice.kind !== "slot" || value.host !== host)) onChange(null);
  }, [choice.kind, host, value, onChange]);

  if (!info || choice.kind === "none") return null;
  if (choice.kind === "covered") {
    return (
      <div className={"lh-create" + (choice.coverage === "own" ? "" : " lh-gift")} data-testid="lh-create">
        {choice.coverage === "own" ? <>✅ {t("{host} is monitored", { host })}</> : <><span aria-hidden="true">🎁</span> {t("{host} is monitored for free — on us", { host })}</>}
      </div>
    );
  }
  if (choice.kind === "slot") {
    return (
      <label className="lp-check lh-create" data-testid="lh-create">
        <input type="checkbox" checked={!!value?.monitor} onChange={(e) => onChange(e.target.checked ? { host, monitor: true } : null)} />{" "}
        {t("Monitor {host} and alert me when this link breaks", { host })}
      </label>
    );
  }
  if (choice.kind === "overQuota") return null;
  if (!info.entitled && info.quota.limit === 0 && info.quota.bonus === 0) {
    // the Free plan: a quiet hint, not a nag on every link
    return (
      <div className="lh-create muted" data-testid="lh-create">
        {t("Want to know when {host} breaks? Link monitoring comes with paid plans — or invite a friend.", { host })}{" "}
        <UpgradeOrInvite field="maxMonitoredHosts" />
      </div>
    );
  }
  return (
    <div className="lh-create muted" data-testid="lh-create">
      {t("Every monitored host of your plan is taken — upgrade or invite a friend to monitor {host} too.", { host })} <UpgradeOrInvite field="maxMonitoredHosts" />
    </div>
  );
}
