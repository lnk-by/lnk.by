// "Ask lnk.by", the AI assistant's slide-over (docs/HELP_ASSISTANT.md). The conversation is kept in this
// browser tab only (sessionStorage, per organization); the server stores no transcript, only a count.
import { useEffect, useRef, useState } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import { api, ApiError } from "../api/client";
import type { AssistantAllowance, AssistantTurn } from "../api/types";
import { supportHref } from "../lib/helpBus";
import { t } from "../lib/i18n";
import { Markdown } from "../lib/markdown";
import { session } from "../lib/session";
import { useEscape } from "../lib/useEscape";
import { UpgradeOrInvite } from "./Upgrade";

interface Shown extends AssistantTurn {
  handover?: boolean;
}

const MAX_KEPT = 12; // turns sent back as history (the server keeps at most 12)
const storeKey = () => `lnkby.assistant.${session.orgId ?? "none"}`;

function load(): Shown[] {
  try {
    const v = JSON.parse(sessionStorage.getItem(storeKey()) ?? "[]");
    return Array.isArray(v) ? v.filter((x) => x && (x.role === "user" || x.role === "assistant") && typeof x.text === "string") : [];
  } catch {
    return [];
  }
}

export function AssistantPanel({ allowance, onClose, onUsage }: {
  allowance: AssistantAllowance | null;
  onClose: () => void;
  onUsage: (a: AssistantAllowance) => void;
}) {
  const location = useLocation();
  const navigate = useNavigate();
  const [turns, setTurns] = useState<Shown[]>(load);
  const [question, setQuestion] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<{ status: number; message: string } | null>(null);
  const endRef = useRef<HTMLDivElement>(null);
  useEscape(onClose);

  useEffect(() => {
    sessionStorage.setItem(storeKey(), JSON.stringify(turns.slice(-MAX_KEPT * 2)));
    endRef.current?.scrollIntoView?.({ block: "end" });
  }, [turns]);

  async function ask() {
    const q = question.trim();
    if (!q || busy) return;
    setBusy(true);
    setError(null);
    const history = turns.slice(-MAX_KEPT).map(({ role, text }) => ({ role, text }));
    setTurns((cur) => [...cur, { role: "user", text: q }]);
    setQuestion("");
    try {
      const a = await api.assistantAsk(q, history, location.pathname);
      setTurns((cur) => [...cur, { role: "assistant", text: a.answer, handover: a.handover }]);
      if (allowance) onUsage({ ...allowance, used: a.used, limit: a.limit, remaining: a.remaining });
    } catch (e) {
      // the question was not answered: take it out of the conversation and back into the box
      setTurns((cur) => cur.slice(0, -1));
      setQuestion(q);
      setError({ status: e instanceof ApiError ? e.status : 0, message: e instanceof Error ? e.message : String(e) });
    } finally {
      setBusy(false);
    }
  }

  const go = (path: string) => {
    navigate(path);
  };

  const remaining = allowance && allowance.remaining >= 0
    ? t("{count} questions left this month", { count: allowance.remaining })
    : null;

  return (
    <div className="slideover-overlay" onClick={onClose}>
      <aside className="slideover assistant" role="dialog" aria-label={t("Ask lnk.by")} onClick={(e) => e.stopPropagation()}>
        <div className="modal-head">
          <div>
            <h2>✨ {t("Ask lnk.by")}</h2>
            {remaining && <div className="sub">{remaining}</div>}
          </div>
          <div style={{ display: "flex", gap: 6 }}>
            {turns.length > 0 && <button className="iconbtn" onClick={() => setTurns([])} title={t("Start over")}>↺</button>}
            <button className="iconbtn" onClick={onClose} aria-label={t("Close")}>✕</button>
          </div>
        </div>
        <div className="modal-body assistant-body">
          {turns.length === 0 && (
            <div className="muted assistant-intro">
              <p>{t("Ask how to do something in lnk.by, or about your links, usage, routers and plan. The assistant only reads; it never changes anything.")}</p>
            </div>
          )}
          {turns.map((m, i) => (
            <div key={i} className={"assistant-msg " + m.role}>
              {m.role === "assistant" ? <Markdown text={m.text} onNavigate={go} /> : <p>{m.text}</p>}
              {m.handover && (
                <p className="muted">
                  <a href={supportHref(t("Help with lnk.by"))}>{t("Contact support")}</a>
                </p>
              )}
            </div>
          ))}
          {busy && <div className="assistant-msg assistant"><span className="spinner" /> {t("Thinking…")}</div>}
          {error && (
            <div className="err">
              {error.status === 403
                ? t("Your organization has no assistant questions left this month.")
                : error.status === 429
                  ? t("Too many questions in a row. Wait a minute and try again.")
                  : error.status === 503
                    ? t("The assistant is not available right now.")
                    : t("The assistant couldn't answer. Your question was not counted; try again.")}
              {error.status === 403 && <div style={{ marginTop: 8 }}><UpgradeOrInvite field="assistantQuestionsMonthly" /></div>}
            </div>
          )}
          <div ref={endRef} />
        </div>
        <form className="assistant-ask" onSubmit={(e) => { e.preventDefault(); void ask(); }}>
          <textarea
            className="fld-input"
            rows={2}
            maxLength={2000}
            value={question}
            placeholder={t("Ask a question…")}
            onChange={(e) => setQuestion(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && !e.shiftKey) {
                e.preventDefault();
                void ask();
              }
            }}
            aria-label={t("Your question")}
          />
          <button className="btn btn-primary" disabled={busy || !question.trim()}>{t("Ask")}</button>
        </form>
        <p className="assistant-privacy muted">
          {t("Answers are written by AI (Anthropic's Claude) and can be wrong. Your question, this conversation and the details the assistant looks up are sent to Anthropic to answer; lnk.by keeps only the number of questions.")}
        </p>
      </aside>
    </div>
  );
}
