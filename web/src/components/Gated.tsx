import type { ReactNode } from "react";
import { LockOverlay } from "./Upgrade";
import { t } from "../lib/i18n";

// Gate a stats section behind the plan's stats level. Stats are always collected; lower
// tiers just see the section blurred with an upgrade nudge (a marketing tease, not a wall).
// Shared by the single-link and per-campaign analytics views.
export function Gated({ need, level, children }: { need: number; level: number; children: ReactNode }) {
  if (level >= need) return <>{children}</>;
  return (
    <div className="locked-wrap">
      <div className="locked-content" aria-hidden="true">
        {children}
      </div>
      <LockOverlay note={t("Available on a higher plan")} />
    </div>
  );
}
