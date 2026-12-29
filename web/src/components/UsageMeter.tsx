// Usage meters (docs/USAGE.md): "2 of 5 campaigns", a thin bar, "🎁 +3 bonus", and — from the superadmin's
// threshold (default: always) and always when full — Upgrade and "Get more free — invite a friend". The
// invite button only for what the current referral formula rewards; plain members are told to ask an
// admin. Rules: lib/usage.ts.
import { Link, useNavigate } from "react-router-dom";
import type { ReferralTerms, UsageField, UsageMeter as Meter } from "../api/types";
import { t } from "../lib/i18n";
import { lockedActions, meterActions, meterLabel, meterLevel, rewardHint, rewardLine, rewardableFields, usedPct, type MeterActions } from "../lib/usage";
import type { UsageState } from "../lib/useUsage";
import { BonusIcon } from "./BonusIcon";
import { isRequestMeter, newRequestPath } from "../lib/requests";

/** "Get more free — invite a friend" → the Referral bonus page, with the real reward as its tooltip. */
export function InviteButton({ field, terms, small = true, label }: { field?: string | null; terms: ReferralTerms | null; small?: boolean; label?: string }) {
  const hint = field ? rewardHint(terms, field) : null;
  return (
    <Link to="/referrals" className={"btn btn-ghost btn-bonus" + (small ? " btn-sm" : "")} title={hint ?? undefined}>
      <BonusIcon /> {label ?? t("Get more free — invite a friend")}
    </Link>
  );
}

/**
 * The always-visible "🎁 +10 short links per $1 your friends pay a month" line: what a paying friend adds to
 * this feature, from the current formula. Admins only (members can't earn it), nothing when not rewarded.
 */
export function RewardHintLine({ field, terms, isAdmin }: { field?: string | null; terms: ReferralTerms | null; isAdmin: boolean }) {
  const line = isAdmin && field ? rewardLine(terms, field) : null;
  if (!line) return null;
  return (
    <Link to="/referrals" className="usage-hint" title={t("Get more free — invite a friend")}>
      <BonusIcon /> {line}
    </Link>
  );
}

/** Upgrade / Invite / "ask an admin", as decided by lib/usage. */
export function NudgeActions({
  actions,
  field,
  terms,
  orgName,
  small = true,
  upgradeLabel,
}: {
  actions: MeterActions;
  field?: string | null;
  terms: ReferralTerms | null;
  orgName: string;
  small?: boolean;
  upgradeLabel?: string;
}) {
  const navigate = useNavigate();
  if (!actions.show) return null;
  if (actions.askAdmin) {
    return (
      <span className="usage-ask">
        {orgName ? t("Ask an admin of {org} to upgrade", { org: orgName }) : t("Ask an admin of your organization to upgrade")}
        {isRequestMeter(field) && (
          <>
            {" "}
            <Link className={"btn btn-ghost" + (small ? " btn-sm" : "")} to={newRequestPath({ type: "more_capacity", meter: field })}>
              {t("Request more")}
            </Link>
          </>
        )}
      </span>
    );
  }
  return (
    <span className="usage-actions">
      {actions.upgrade && (
        <button type="button" className={"btn btn-primary" + (small ? " btn-sm" : "")} onClick={() => navigate("/plan")}>
          {upgradeLabel ?? t("Upgrade")}
        </button>
      )}
      {actions.invite && <InviteButton field={field} terms={terms} small={small} />}
    </span>
  );
}

/** One meter. `meter` overrides the one from the state (e.g. links in this campaign). */
export function UsageMeter({
  field,
  state,
  meter,
  showActions = true,
}: {
  field: UsageField | "maxUrlsPerCampaign";
  state: UsageState;
  meter?: Meter;
  showActions?: boolean;
}) {
  const m = meter ?? (field === "maxUrlsPerCampaign" ? state.usage?.campaign : state.usage?.meters[field]);
  if (!m || !state.usage) return null;
  const pct = usedPct(m);
  const level = meterLevel(m);
  const actions = meterActions({
    meter: m,
    field,
    thresholdPct: state.usage.nudgeThresholdPct,
    isAdmin: state.usage.isAdmin,
    rewardable: rewardableFields(state.terms),
  });
  return (
    <div className={"usage-meter usage-" + level}>
      <span className="usage-label">{meterLabel(field, m)}</span>
      {pct !== null && (
        <span className="usage-bar" role="progressbar" aria-valuemin={0} aria-valuemax={100} aria-valuenow={pct} aria-label={meterLabel(field, m)}>
          <span style={{ width: `${Math.max(pct, m.used > 0 ? 3 : 0)}%` }} />
        </span>
      )}
      {m.bonus > 0 && (
        <span className="usage-bonus" title={t("Added by the Referral bonus or a comp, on top of the plan")}>
          <BonusIcon /> {t("+{count} bonus", { count: m.bonus })}
        </span>
      )}
      {showActions && <NudgeActions actions={actions} field={field} terms={state.terms} orgName={state.orgName} />}
      {m.limit >= 0 && <RewardHintLine field={field === "maxUrlsPerCampaign" ? null : field} terms={state.terms} isAdmin={state.usage.isAdmin} />}
    </div>
  );
}

/** Whether the meter is full (create is refused): the page swaps Create for the nudge. */
export function meterFull(state: UsageState, field: UsageField | "maxUrlsPerCampaign"): boolean {
  const m = field === "maxUrlsPerCampaign" ? state.usage?.campaign : state.usage?.meters[field];
  return !!m && m.limit >= 0 && m.used >= m.limit;
}

/** Shown instead of Create when the limit is full: Upgrade and (when rewarded) Invite, big. */
export function FullActions({ field, state }: { field: UsageField | "maxUrlsPerCampaign"; state: UsageState }) {
  if (!state.usage) return null;
  const actions = lockedActions(field, state.usage.isAdmin, rewardableFields(state.terms));
  return <NudgeActions actions={actions} field={field} terms={state.terms} orgName={state.orgName} small={false} upgradeLabel={t("Upgrade for more")} />;
}

/** A small "Usage" list of meters (the Plan screen). */
export function UsageList({ state, fields }: { state: UsageState; fields: (UsageField | "maxUrlsPerCampaign")[] }) {
  if (!state.usage) return null;
  return (
    <div className="usage-list">
      {fields.map((f) => (
        <UsageMeter key={f} field={f} state={state} />
      ))}
    </div>
  );
}

