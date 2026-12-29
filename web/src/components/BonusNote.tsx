// What additive grants (the Referral bonus, superadmin comps) add to the organization's plan. Shown next
// to the plan; plan prices and comparisons never include it.
import { Link } from "react-router-dom";
import type { Entitlements } from "../api/types";
import { bonusSummary, hasBonus } from "../lib/bonus";
import { t } from "../lib/i18n";
import { BonusIcon } from "./BonusIcon";

export function BonusNote({ ent, onPlans = false }: { ent: Entitlements | null; onPlans?: boolean }) {
  if (!ent || !hasBonus(ent)) return null;
  const bonus = bonusSummary(ent);
  return (
    <div className="muted" style={{ fontSize: 13, marginBottom: 12 }}>
      <BonusIcon /> {onPlans ? t("Your bonus stays on any plan: {bonus}.", { bonus }) : t("Bonus on top of the plan: {bonus}.", { bonus })}{" "}
      <Link to="/referrals">{t("Referral bonus →")}</Link>
    </div>
  );
}
