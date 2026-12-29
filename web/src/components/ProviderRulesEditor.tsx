// System settings → Payment providers (superadmin): the geo rules choosing which payment providers a
// checkout offers — billing country → providers in order of preference, plus the default list — and
// every provider lnk.by knows with its status (docs/BILLING.md, "Geo rules").
import { useEffect, useState } from "react";
import { api } from "../api/client";
import type { ProviderRule, ProviderStatus, ProviderRulesView } from "../api/types";
import { t } from "../lib/i18n";
import { CountrySelect } from "./CountrySelect";

function statusText(p: ProviderStatus | undefined): string {
  if (!p) return t("unknown");
  if (p.configured) return p.test ? t("configured · test payments") : t("configured · live");
  if (p.note === "not built into this server") return t("not built into this server");
  if (p.note === "off when BILLING_LIVE=true") return t("off on a live deployment");
  return t("not configured");
}

// An ordered list of providers: move up, remove, add one of the rest.
function ProviderList({ value, onChange, providers }: { value: string[]; onChange: (v: string[]) => void; providers: ProviderStatus[] }) {
  const byName = new Map(providers.map((p) => [p.name, p]));
  const rest = providers.filter((p) => !value.includes(p.name));
  function up(i: number) {
    const v = [...value];
    [v[i - 1], v[i]] = [v[i], v[i - 1]];
    onChange(v);
  }
  return (
    <div className="provider-list">
      {value.length === 0 && <span className="muted">{t("No providers")}</span>}
      {value.map((name, i) => {
        const p = byName.get(name);
        return (
          <span key={name} className={"pill" + (p?.configured ? "" : " pill-pending")} title={statusText(p)}>
            {i + 1}. {p?.displayName ?? name}
            {!p?.configured && " ⚠"}
            {i > 0 && (
              <button type="button" className="link-btn" aria-label={t("Move up")} title={t("Move up")} onClick={() => up(i)}>
                ↑
              </button>
            )}
            <button type="button" className="link-btn" aria-label={t("Remove")} title={t("Remove")} onClick={() => onChange(value.filter((x) => x !== name))}>
              ✕
            </button>
          </span>
        );
      })}
      {rest.length > 0 && (
        <select
          className="filter-select"
          value=""
          aria-label={t("Add a provider")}
          onChange={(e) => e.target.value && onChange([...value, e.target.value])}
        >
          <option value="">{t("+ Add a provider")}</option>
          {rest.map((p) => (
            <option key={p.name} value={p.name}>
              {p.displayName} ({statusText(p)})
            </option>
          ))}
        </select>
      )}
    </div>
  );
}

export function ProviderRulesEditor() {
  const [view, setView] = useState<ProviderRulesView | null>(null);
  const [rules, setRules] = useState<ProviderRule[]>([]);
  const [defaults, setDefaults] = useState<string[]>([]);
  const [dirty, setDirty] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);

  function apply(v: ProviderRulesView) {
    setView(v);
    setRules(v.rules.map((r) => ({ ...r, providers: [...r.providers] })));
    setDefaults([...v.default]);
    setDirty(false);
  }

  useEffect(() => {
    api.providerRules().then(apply, (e) => setError(e instanceof Error ? e.message : t("Failed to load.")));
  }, []);

  function edit(f: () => void) {
    f();
    setDirty(true);
    setNotice(null);
  }

  async function save() {
    setBusy(true);
    setError(null);
    try {
      apply(await api.setProviderRules(rules, defaults));
      setNotice(t("Payment provider rules saved."));
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't save the rules."));
    } finally {
      setBusy(false);
    }
  }

  if (!view) {
    return (
      <div className="card pad" style={{ marginBottom: 16 }}>
        {error ? <div className="err">{error}</div> : <span className="spinner" />}
      </div>
    );
  }
  const providers = view.providers;
  return (
    <div className="card" style={{ marginBottom: 16 }}>
      <div className="list-toolbar">
        <h2 style={{ margin: 0, fontSize: 15 }}>{t("Payment providers")}</h2>
      </div>
      <div className="pad">
        <div className="muted" style={{ fontSize: 13, marginBottom: 12 }}>
          {t("Which payment providers a checkout offers, by the customer's billing country, in order of preference. Only configured providers are offered; when none of a country's providers is configured, the default list applies.")}
        </div>
        {error && <div className="err">{error}</div>}
        {notice && <div className="ok-note">{notice}</div>}

        <div className="table-wrap">
          <table className="links">
            <thead>
              <tr>
                <th>{t("Provider")}</th>
                <th>{t("Status")}</th>
                <th>{t("Payment methods")}</th>
              </tr>
            </thead>
            <tbody>
              {providers.map((p) => (
                <tr key={p.name}>
                  <td>
                    <strong>{p.displayName}</strong> <span className="muted mono" dir="ltr">{p.name}</span>
                    {p.default && <span className="pill" style={{ marginInlineStart: 6 }} title="PAYMENT_PROVIDER">{t("default")}</span>}
                  </td>
                  <td className={p.configured ? "" : "muted"}>{statusText(p)}</td>
                  <td className="muted">{p.methods.join(", ")}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>

        <div className="table-wrap" style={{ marginTop: 16 }}>
          <table className="links">
            <thead>
              <tr>
                <th>{t("Billing country")}</th>
                <th>{t("Providers, in order")}</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {rules.map((r, i) => (
                <tr key={i}>
                  <td>
                    <CountrySelect
                      value={r.country}
                      emptyLabel={t("— Choose —")}
                      onChange={(c) => edit(() => setRules((rs) => rs.map((x, j) => (j === i ? { ...x, country: c } : x))))}
                    />
                  </td>
                  <td>
                    <ProviderList
                      value={r.providers}
                      providers={providers}
                      onChange={(v) => edit(() => setRules((rs) => rs.map((x, j) => (j === i ? { ...x, providers: v } : x))))}
                    />
                  </td>
                  <td style={{ textAlign: "end" }}>
                    <button type="button" className="iconbtn" title={t("Remove rule")} aria-label={t("Remove rule")} onClick={() => edit(() => setRules((rs) => rs.filter((_, j) => j !== i)))}>
                      ✕
                    </button>
                  </td>
                </tr>
              ))}
              <tr>
                <td>
                  <strong>{t("Everyone else")}</strong>
                </td>
                <td>
                  <ProviderList value={defaults} providers={providers} onChange={(v) => edit(() => setDefaults(v))} />
                </td>
                <td />
              </tr>
            </tbody>
          </table>
        </div>
        <div style={{ display: "flex", gap: 8, marginTop: 12 }}>
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => edit(() => setRules((rs) => [...rs, { country: "", providers: [] }]))}>
            {t("+ Add rule")}
          </button>
          <button type="button" className="btn btn-primary btn-sm" disabled={!dirty || busy} onClick={() => void save()}>
            {busy ? <span className="spinner" /> : t("Save")}
          </button>
          {dirty && (
            <button type="button" className="btn btn-ghost btn-sm" disabled={busy} onClick={() => apply(view)}>
              {t("Discard changes")}
            </button>
          )}
        </div>
        {view.live && !providers.some((p) => p.configured) && <div className="err" style={{ marginTop: 8 }}>{t("Billing is live but no payment provider is configured.")}</div>}
      </div>
    </div>
  );
}
