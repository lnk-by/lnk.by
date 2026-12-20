import { useEffect, useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { api } from "../api/client";
import type { Payment } from "../api/types";
import { t } from "../lib/i18n";
import { formatMoney } from "../lib/money";

// The fake payment provider's checkout page (development): stands in for a real provider's card page.
// Pay and Decline report the result straight to lnk.by, then return to the plans page.
export default function FakeCheckout() {
  const { id = "" } = useParams();
  const navigate = useNavigate();
  const [payment, setPayment] = useState<Payment | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState<null | "pay" | "decline">(null);

  useEffect(() => {
    api
      .fakeCheckout(id)
      .then((r) => setPayment(r.payment))
      .catch((e) => setError(e instanceof Error ? e.message : t("Failed to load.")));
  }, [id]);

  async function finish(pay: boolean) {
    setBusy(pay ? "pay" : "decline");
    setError(null);
    try {
      const r = await api.fakeCheckoutResult(id, pay);
      navigate(r.returnPath);
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Request failed."));
      setBusy(null);
    }
  }

  const q = payment?.quote;
  return (
    <div className="card fake-checkout">
      <div>
        <span className="pill pill-pending">{t("Test payments")}</span>
      </div>
      <h1>{t("Test checkout")}</h1>
      <p className="muted">{t("This page stands in for a payment provider. No card is needed and no money moves.")}</p>
      {error && <div className="err">{error}</div>}
      {payment && q && (
        <>
          <div>
            <div className="muted">
              {q.period === "year"
                ? t("{plan}, yearly", { plan: q.planName })
                : t("{plan}, monthly", { plan: q.planName })}
            </div>
            <div className="amount">{formatMoney(payment.amountMinor, payment.currency, true)}</div>
          </div>
          {payment.status === "pending" ? (
            <div className="actions">
              <button className="btn btn-ghost" disabled={busy !== null} onClick={() => void finish(false)}>
                {busy === "decline" ? <span className="spinner" /> : t("Decline")}
              </button>
              <button className="btn btn-primary" disabled={busy !== null} onClick={() => void finish(true)}>
                {busy === "pay" ? <span className="spinner" /> : t("Pay")}
              </button>
            </div>
          ) : (
            <p>
              {payment.status === "succeeded" ? t("This payment is already paid.") : t("This payment was declined.")}{" "}
              <Link to="/plan">{t("Back to plans")}</Link>
            </p>
          )}
        </>
      )}
      {!payment && !error && <span className="spinner" />}
    </div>
  );
}
