// The "?" help panel (docs/HELP_ASSISTANT.md): a slide-over with the current screen's short help, its
// guided tour, related screens, "Ask lnk.by" when the organization has it (or how to get it), and Contact
// support.
import { useEffect, useState } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import { api } from "../api/client";
import type { AssistantAllowance, Plan } from "../api/types";
import { helpFor } from "../lib/help";
import { supportHref } from "../lib/helpBus";
import { t } from "../lib/i18n";
import { startTour } from "../lib/tours";
import { useEscape } from "../lib/useEscape";
import { UpgradeOrInvite } from "./Upgrade";

/** The cheapest public plan that includes the assistant (its name for the "available on" line). */
export function assistantPlan(plans: Plan[]): Plan | null {
  return plans
    .filter((p) => p.assistantQuestionsMonthly !== 0 && p.audience === "everyone")
    .sort((a, b) => a.priceCents - b.priceCents || a.plan - b.plan)[0] ?? null;
}

export function HelpPanel({ allowance, onClose, onAsk }: {
  allowance: AssistantAllowance | null;
  onClose: () => void;
  onAsk: () => void;
}) {
  const location = useLocation();
  const navigate = useNavigate();
  const topic = helpFor(location.pathname);
  const [tourNote, setTourNote] = useState<string | null>(null);
  const [plan, setPlan] = useState<Plan | null>(null);
  useEscape(onClose);

  const unavailable = allowance?.configured && !allowance.available;
  useEffect(() => {
    if (!unavailable) return;
    api.listPlans().then((ps) => setPlan(assistantPlan(ps)), () => {});
  }, [unavailable]);

  async function tour() {
    if (!topic?.tour) return;
    const id = topic.tour;
    onClose();
    // let the panel close before the tour measures the page
    window.setTimeout(() => {
      void startTour(id).then((ok) => {
        if (!ok) setTourNote(t("The tour starts the next time this editor opens."));
      });
    }, 50);
  }

  const go = (to: string) => {
    navigate(to);
    onClose();
  };

  return (
    <div className="slideover-overlay" onClick={onClose}>
      <aside className="slideover" role="dialog" aria-label={t("Help")} onClick={(e) => e.stopPropagation()}>
        <div className="modal-head">
          <h2>{topic ? topic.title : t("Help")}</h2>
          <button className="iconbtn" onClick={onClose} aria-label={t("Close")}>✕</button>
        </div>
        <div className="modal-body help-body">
          {topic ? (
            <>
              <p>{topic.purpose}</p>
              <h3>{t("How to")}</h3>
              <ul>
                {topic.howtos.map((h, i) => <li key={i}>{h}</li>)}
              </ul>
              {topic.tour && (
                <p><button className="btn btn-ghost btn-sm" onClick={() => void tour()}>▶ {t("Show the guided tour")}</button></p>
              )}
              {tourNote && <p className="muted">{tourNote}</p>}
              {topic.related.length > 0 && (
                <>
                  <h3>{t("Related")}</h3>
                  <p className="help-related">
                    {topic.related.map((l) => (
                      <a key={l.to} href={l.to} onClick={(e) => { e.preventDefault(); go(l.to); }}>{l.label}</a>
                    ))}
                  </p>
                </>
              )}
            </>
          ) : (
            <p>{t("Pick a screen in the menu to see its help.")}</p>
          )}

          <div className="help-ask">
            {allowance?.available ? (
              <button className="btn btn-primary btn-sm" onClick={onAsk}>✨ {t("Ask the assistant")}</button>
            ) : unavailable ? (
              <>
                <p className="muted">
                  {plan
                    ? t("Ask lnk.by, the AI assistant, is available on the {plan} plan or with the Referral bonus 🎁.", { plan: plan.name })
                    : t("Ask lnk.by, the AI assistant, is available on premium plans or with the Referral bonus 🎁.")}
                </p>
                <UpgradeOrInvite field="assistantQuestionsMonthly" />
              </>
            ) : null}
            <p className="muted" style={{ marginTop: 12 }}>
              {t("Still stuck?")} <a href={supportHref(t("Help with lnk.by"))}>{t("Contact support")}</a>
            </p>
          </div>
        </div>
      </aside>
    </div>
  );
}
