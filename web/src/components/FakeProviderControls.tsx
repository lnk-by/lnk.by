// Superadmin test controls of a test payment provider (the fake one), shown on an organization's /plan page
// and on the Payments screen filtered to that organization: "Decline renewals (test)" and "Renew now (test)"
// (or, past due, "Retry the payment now (test)"). Callers render it only for a superadmin while the active
// provider is a test one and the organization has a subscription.
import { useState } from "react";
import { api } from "../api/client";
import { t } from "../lib/i18n";
import { TestBadge } from "./BillingQuote";

export default function FakeProviderControls({
  orgId,
  live,
  pastDue,
  declines,
  onChanged,
  setError,
}: {
  orgId: string;
  live: boolean; // active or past due: there is a renewal to run
  pastDue: boolean;
  declines: boolean;
  onChanged: () => void;
  setError: (e: string | null) => void;
}) {
  const [busy, setBusy] = useState(false);

  async function act(f: () => Promise<unknown>) {
    setBusy(true);
    setError(null);
    try {
      await f();
      onChanged();
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Request failed."));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="sub-card-dev">
      <TestBadge />
      <label className="af-check">
        <input type="checkbox" checked={declines} disabled={busy} onChange={(e) => void act(() => api.setFakeDeclines(orgId, e.target.checked))} />{" "}
        {t("Decline renewals (test)")}
      </label>
      {live && (
        <button className="btn btn-ghost btn-sm" disabled={busy} onClick={() => void act(() => api.fakeRenewNow(orgId))}>
          {pastDue ? t("Retry the payment now (test)") : t("Renew now (test)")}
        </button>
      )}
    </div>
  );
}
