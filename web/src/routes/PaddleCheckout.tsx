import { useEffect, useRef, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { api } from "../api/client";
import { t } from "../lib/i18n";

// Paddle's default payment link (docs/BILLING.md, "Paddle"): Paddle sends the customer here with
// ?_ptxn=<transaction id>. The page loads Paddle.js with the public client-side token and opens the
// checkout of that transaction (https://developer.paddle.com/paddlejs/overview). When it completes it
// returns to the plans page; closing it without paying returns as canceled.

const PADDLE_JS = "https://cdn.paddle.com/paddle/v2/paddle.js";

interface PaddleEvent {
  name?: string;
}

interface PaddleGlobal {
  Environment: { set: (env: string) => void };
  Initialize: (opts: { token: string; eventCallback?: (e: PaddleEvent) => void }) => void;
  Checkout: { open: (opts: { transactionId: string; settings?: Record<string, unknown> }) => void };
}

function loadPaddle(): Promise<PaddleGlobal> {
  const w = window as unknown as { Paddle?: PaddleGlobal };
  if (w.Paddle) return Promise.resolve(w.Paddle);
  return new Promise((resolve, reject) => {
    const s = document.createElement("script");
    s.src = PADDLE_JS;
    s.async = true;
    s.onload = () => (w.Paddle ? resolve(w.Paddle) : reject(new Error("Paddle.js")));
    s.onerror = () => reject(new Error("Paddle.js"));
    document.head.appendChild(s);
  });
}

export default function PaddleCheckout() {
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const txn = params.get("_ptxn") ?? "";
  const [error, setError] = useState<string | null>(null);
  const completed = useRef(false);
  const started = useRef(false);

  useEffect(() => {
    if (!txn) {
      setError(t("This payment link is incomplete."));
      return;
    }
    if (started.current) return;
    started.current = true;
    (async () => {
      try {
        const cfg = await api.providerClientConfig("paddle");
        const paddle = await loadPaddle();
        if (cfg.environment === "sandbox") paddle.Environment.set("sandbox");
        paddle.Initialize({
          token: cfg.token,
          eventCallback: (e) => {
            if (e.name === "checkout.completed") {
              completed.current = true;
              navigate("/plan?checkout=success");
            } else if (e.name === "checkout.closed" && !completed.current) {
              navigate("/plan?checkout=cancel");
            }
          },
        });
        paddle.Checkout.open({ transactionId: txn });
      } catch {
        setError(t("Couldn't open the payment page. Please try again later."));
      }
    })();
  }, [txn, navigate]);

  return (
    <div className="card fake-checkout">
      {error ? (
        <>
          <div className="err">{error}</div>
          <Link to="/plan">{t("Back to plans")}</Link>
        </>
      ) : (
        <div className="empty">
          <span className="spinner" /> {t("Opening the payment page…")}
        </div>
      )}
    </div>
  );
}
