import { useNavigate } from "react-router-dom";
import { t } from "../lib/i18n";
import { lockedActions, rewardableFields } from "../lib/usage";
import { useBonusContext } from "../lib/useUsage";
import { NudgeActions, RewardHintLine } from "./UsageMeter";

// One consistent upgrade control used everywhere we surface a locked/premium feature, so
// the "Upgrade" button always looks the same and always lands on the plan screen.
export function UpgradeButton({ label, small = true }: { label?: string; small?: boolean }) {
  const navigate = useNavigate();
  return (
    <button type="button" className={"btn btn-primary" + (small ? " btn-sm" : "")} onClick={() => navigate("/plan")}>
      {label ?? t("Upgrade")}
    </button>
  );
}

/**
 * Upgrade, plus "Get more free — invite a friend" when the Referral bonus can unlock or raise `field` (a
 * milestone like custom short codes, or a rewarded limit); plain members are told to ask an admin. Until
 * the caller's role is known it is a plain Upgrade button.
 */
export function UpgradeOrInvite({ field, label, small = true, hint = true }: { field?: string | null; label?: string; small?: boolean; hint?: boolean }) {
  const ctx = useBonusContext();
  if (!ctx.ready) return <UpgradeButton label={label} small={small} />;
  const actions = lockedActions(field ?? null, ctx.isAdmin, rewardableFields(ctx.terms));
  return (
    <>
      <NudgeActions actions={actions} field={field} terms={ctx.terms} orgName={ctx.orgName} small={small} upgradeLabel={label} />
      {hint && <RewardHintLine field={field} terms={ctx.terms} isAdmin={ctx.isAdmin} />}
    </>
  );
}

/** Only the "🎁 … with N paying friends" line for `field` (admins, when the formula rewards it). */
export function BonusHint({ field }: { field: string }) {
  const ctx = useBonusContext();
  if (!ctx.ready) return null;
  return <RewardHintLine field={field} terms={ctx.terms} isAdmin={ctx.isAdmin} />;
}

// Overlay for a blurred/locked block (its content is rendered behind it, blurred by CSS). `field` is the
// entitlement it needs (e.g. qrStats), so the bonus can be offered when it unlocks it.
export function LockOverlay({ note, field }: { note: string; field?: string }) {
  return (
    <div className="locked-overlay">
      <span className="locked-ico">🔒</span>
      <p>{note}</p>
      <UpgradeOrInvite field={field} label={t("Upgrade to unlock")} />
    </div>
  );
}
