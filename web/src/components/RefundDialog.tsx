// The Payments screen's refund dialog (docs/BILLING.md, "Refunds"; superadmin): the whole remaining amount
// or part of it (typed in major units with the currency's decimals), a required reason, and "also cancel
// the subscription now". One idempotency key per attempt, so a double click never refunds twice.
import { useState } from "react";
import { api } from "../api/client";
import type { AdminPayment, RefundResult } from "../api/types";
import { useOverlayClose } from "../lib/useOverlayClose";
import { t } from "../lib/i18n";
import { formatMoney } from "../lib/money";
import { minorToInput, paymentKindLabel, parseMinorAmount } from "../lib/billing";

const newKey = () =>
  typeof crypto !== "undefined" && "randomUUID" in crypto ? crypto.randomUUID() : `${Date.now()}-${Math.random().toString(36).slice(2)}`;

export default function RefundDialog({
  payment: p,
  onDone,
  onClose,
}: {
  payment: AdminPayment;
  onDone: (r: RefundResult) => void;
  onClose: () => void;
}) {
  const [mode, setMode] = useState<"full" | "partial">("full");
  const [amount, setAmount] = useState(minorToInput(p.refundableMinor, p.minorDigits));
  const [reason, setReason] = useState("");
  const [cancel, setCancel] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [key, setKey] = useState(newKey);
  const overlay = useOverlayClose(() => !busy && onClose());

  const left = p.refundableMinor;
  const partial = mode === "partial" ? parseMinorAmount(amount, p.minorDigits) : left;
  const amountError =
    mode === "partial" && (partial === null || partial <= 0)
      ? t("Enter an amount like {example}.", { example: minorToInput(Math.min(left, 10 ** p.minorDigits * 5), p.minorDigits) })
      : partial !== null && partial > left
        ? t("At most {amount} can be refunded.", { amount: formatMoney(left, p.currency, true) })
        : null;
  const canSubmit = !busy && !amountError && reason.trim() !== "";

  async function submit() {
    if (!canSubmit || partial === null) return;
    setBusy(true);
    setError(null);
    try {
      const r = await api.adminRefund(p.id, {
        amount: mode === "partial" ? partial : undefined,
        reason: reason.trim(),
        cancel,
        idempotencyKey: key,
      });
      onDone(r);
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Request failed."));
      setKey(newKey()); // the next attempt is a new request
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="modal-overlay" {...overlay}>
      <div className="modal confirm-modal" role="dialog" aria-modal="true" aria-label={t("Refund")} onClick={(e) => e.stopPropagation()}>
        <div className="confirm-body">
          <h2>{t("Refund a payment")}</h2>
          <div className="confirm-text">
            {paymentKindLabel(p.kind)} · {p.planName} · {p.org.name} · {formatMoney(p.amountMinor, p.currency, true)}
            {p.refundedMinor > 0 && <> · {t("already refunded: {amount}", { amount: formatMoney(p.refundedMinor, p.currency, true) })}</>}
          </div>
          {error && <div className="err" style={{ marginTop: 10 }}>{error}</div>}
          <div style={{ display: "grid", gap: 8, marginTop: 12 }}>
            <label className="af-check" style={{ alignSelf: "start", padding: 0 }}>
              <input type="radio" name="refund-mode" checked={mode === "full"} onChange={() => setMode("full")} />{" "}
              {p.refundedMinor > 0
                ? t("The rest: {amount}", { amount: formatMoney(left, p.currency, true) })
                : t("Full refund: {amount}", { amount: formatMoney(left, p.currency, true) })}
            </label>
            <label className="af-check" style={{ alignSelf: "start", padding: 0 }}>
              <input type="radio" name="refund-mode" checked={mode === "partial"} onChange={() => setMode("partial")} /> {t("Partial refund")}
            </label>
            {mode === "partial" && (
              <label className="sched-field">
                <span>{t("Amount ({currency})", { currency: p.currency })}</span>
                <input className="fld-input" dir="ltr" inputMode="decimal" value={amount} onChange={(e) => setAmount(e.target.value)} autoFocus />
              </label>
            )}
            {amountError && <div className="muted" style={{ color: "var(--bad)", fontSize: 13 }}>{amountError}</div>}
            <label className="sched-field">
              <span>{t("Reason (required; kept in the payment details and the audit log)")}</span>
              <textarea className="fld-input" rows={3} maxLength={1000} value={reason} onChange={(e) => setReason(e.target.value)} style={{ resize: "vertical" }} />
            </label>
            <label className="af-check" style={{ alignSelf: "start", padding: 0 }}>
              <input type="checkbox" checked={cancel} onChange={(e) => setCancel(e.target.checked)} /> {t("Also cancel the subscription now")}
            </label>
            {cancel && (
              <div className="err" style={{ margin: 0 }}>
                {t("The subscription ends immediately, not at the end of the period: {org} moves to the Free plan now and its limits apply at once. Nothing is deleted.", { org: p.org.name })}
              </div>
            )}
          </div>
        </div>
        <div className="confirm-actions">
          <button className="btn btn-ghost" onClick={onClose} disabled={busy}>
            {t("Cancel")}
          </button>
          <button className="btn btn-danger" onClick={() => void submit()} disabled={!canSubmit}>
            {busy ? (
              <span className="spinner" />
            ) : cancel ? (
              t("Refund {amount} and cancel", { amount: partial !== null ? formatMoney(partial, p.currency, true) : "—" })
            ) : (
              t("Refund {amount}", { amount: partial !== null ? formatMoney(partial, p.currency, true) : "—" })
            )}
          </button>
        </div>
      </div>
    </div>
  );
}
