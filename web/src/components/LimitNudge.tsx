// Under a refused create ("campaign quota of 10 reached…", "a custom short code is not available…"):
// Upgrade, and the invite option when the Referral bonus raises or unlocks that feature. A refused URL or
// brand-reserved short code offers "Appeal" instead (a prefilled blocked_appeal request, docs/REQUESTS.md;
// the error's e-mail address stays as the fallback). Nothing for other errors.
import { Link } from "react-router-dom";
import { t } from "../lib/i18n";
import { appealableError, newRequestPath } from "../lib/requests";
import { limitErrorField } from "../lib/usage";
import { UpgradeOrInvite } from "./Upgrade";

export function LimitNudge({ error, target }: { error: string | null | undefined; target?: string }) {
  const appeal = appealableError(error);
  if (appeal) {
    const value = appeal.value ?? (appeal.kind === "target" ? target : undefined);
    return (
      <div className="limit-nudge">
        <Link className="btn btn-ghost btn-sm" to={newRequestPath({ type: "blocked_appeal", kind: appeal.kind, value })}>
          {t("Appeal")}
        </Link>
        <span className="muted"> {t("lnk.by reviews it; if it was a mistake, it is allowed at once.")}</span>
      </div>
    );
  }
  const field = limitErrorField(error);
  if (!field) return null;
  return (
    <div className="limit-nudge">
      <UpgradeOrInvite field={field} />
    </div>
  );
}
