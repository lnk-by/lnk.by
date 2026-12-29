// The bonus icon (🎁): one look everywhere the bonus is relevant — the menu, usage meters, the Plan
// screen, promos and limit notices. Decorative: the text next to it carries the meaning.
import { BONUS_ICON } from "../lib/bonus";
import { CONTEST_ICON } from "../lib/contestText";

export function BonusIcon({ className }: { className?: string }) {
  return (
    <span className={"bonus-ico" + (className ? " " + className : "")} aria-hidden="true">
      {BONUS_ICON}
    </span>
  );
}

// The contest icon (🏆): where referral contests show (the rank card, the rules page, the superadmin tab).
export function ContestIcon({ className }: { className?: string }) {
  return (
    <span className={"bonus-ico" + (className ? " " + className : "")} aria-hidden="true">
      {CONTEST_ICON}
    </span>
  );
}
