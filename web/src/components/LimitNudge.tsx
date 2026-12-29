// Under a refused create ("campaign quota of 10 reached…", "a custom short code is not available…"):
// Upgrade, and the invite option when the Referral bonus raises or unlocks that feature. Nothing for
// other errors.
import { limitErrorField } from "../lib/usage";
import { UpgradeOrInvite } from "./Upgrade";

export function LimitNudge({ error }: { error: string | null | undefined }) {
  const field = limitErrorField(error);
  if (!field) return null;
  return (
    <div className="limit-nudge">
      <UpgradeOrInvite field={field} />
    </div>
  );
}
