// Under a refused create ("campaign quota of 10 reached…", "a custom short code is not available…"):
// Upgrade, and the invite option when the Referral bonus raises or unlocks that feature. A refused URL or
// brand-reserved short code offers "Appeal" instead (a prefilled blocked_appeal request, docs/REQUESTS.md;
// the error's e-mail address stays as the fallback). Nothing for other errors. It also reports the error
// to the struggle rules (lib/struggle.ts, this browser only): a plan limit, or the same form error again
// and again, offers a help tip.
import { useEffect } from "react";
import { Link, useLocation } from "react-router-dom";
import { t } from "../lib/i18n";
import { appealableError, newRequestPath } from "../lib/requests";
import { limitErrorField } from "../lib/usage";
import { report } from "../lib/struggle";
import { session } from "../lib/session";
import { UpgradeOrInvite } from "./Upgrade";

export function LimitNudge({ error, target }: { error: string | null | undefined; target?: string }) {
  const appeal = appealableError(error);
  const field = limitErrorField(error);
  const { pathname } = useLocation();
  const appealable = appeal !== null; // a boolean dep: appeal is a new object each render
  useEffect(() => {
    // a refused URL is a decision to appeal, not a struggle with the form
    if (!error || !session.email || appealable) return;
    report(session.email, field ? { kind: "limit", screen: pathname } : { kind: "form-error", screen: pathname, message: error });
  }, [error, field, pathname, appealable]);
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
  if (!field) return null;
  return (
    <div className="limit-nudge">
      <UpgradeOrInvite field={field} />
    </div>
  );
}
