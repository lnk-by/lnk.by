import { useCallback, useEffect, useState, type FormEvent } from "react";
import { api } from "../api/client";
import { SignInPrompt } from "../components/SignInPrompt";
import { useConfirm } from "../components/Confirm";
import { ensureActiveOrg } from "../lib/org";
import { useSession } from "../lib/useSession";
import type { ProtectedEntry, ProtectionKind } from "../api/types";

function msg(e: unknown, fallback: string): string {
  return e instanceof Error ? e.message : fallback;
}

function StatusPill({ status }: { status: string }) {
  return <span className={`pill pill-${status}`}>{status}</span>;
}

export default function BrandProtection() {
  const { isLoggedIn } = useSession();
  const confirm = useConfirm();
  const [list, setList] = useState<ProtectedEntry[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [kind, setKind] = useState<ProtectionKind>("domain");
  const [value, setValue] = useState("");
  const [submitting, setSubmitting] = useState(false);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      await ensureActiveOrg();
      setList(await api.listProtections());
    } catch (e) {
      setError(msg(e, "Failed to load protections."));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (isLoggedIn) void load();
    else setLoading(false);
  }, [isLoggedIn, load]);

  async function submit(e: FormEvent) {
    e.preventDefault();
    const v = value.trim();
    if (!v) return;
    setSubmitting(true);
    setError(null);
    try {
      const entry = await api.requestProtection(kind, v);
      setList((p) => [entry, ...p]);
      setValue("");
    } catch (e) {
      setError(msg(e, "Couldn't submit the request."));
    } finally {
      setSubmitting(false);
    }
  }

  async function withdraw(id: string) {
    const ok = await confirm({
      title: "Withdraw request?",
      body: "This protection request will be withdrawn.",
      confirmLabel: "Withdraw",
      danger: true,
    });
    if (!ok) return;
    setError(null);
    try {
      await api.deleteProtection(id);
      setList((p) => p.filter((x) => x.id !== id));
    } catch (e) {
      setError(msg(e, "Couldn't withdraw the request."));
    }
  }

  if (!isLoggedIn) {
    return (
      <>
        <div className="page-head"><h1>Brand protection</h1></div>
        <SignInPrompt note="Protect your brand domains and reserve short codes." />
      </>
    );
  }

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Brand protection</h1>
          <div className="sub">
            Protect your domain (so look-alike links are flagged) or reserve a short code (so no one else can register it,
            e.g. lnk.by/yourbrand). Requests are reviewed by our team before they take effect.
          </div>
        </div>
      </div>

      {error && <div className="err">{error}</div>}

      <form className="card create" onSubmit={submit}>
        <div className="create-row">
          <select className="filter-select" value={kind} onChange={(e) => setKind(e.target.value as ProtectionKind)}>
            <option value="domain">Domain</option>
            <option value="shortcode">Short code</option>
          </select>
          <label className="field" aria-label="Value to protect">
            <span className="glyph">🛡️</span>
            <input
              type="text"
              placeholder={kind === "domain" ? "yourbrand.com" : "yourbrand"}
              value={value}
              onChange={(e) => setValue(e.target.value)}
            />
          </label>
          <button className="btn btn-primary" disabled={submitting}>
            {submitting ? <span className="spinner" /> : "Request"}
          </button>
        </div>
        <div className="sched-hint">
          {kind === "domain"
            ? "We'll flag shorten attempts whose target domain looks like yours (typosquats, homographs)."
            : "We'll stop anyone else from creating a short link with this code."}
        </div>
      </form>

      <div className="card">
        {loading ? (
          <div className="empty"><span className="spinner" /> Loading…</div>
        ) : list.length === 0 ? (
          <div className="empty">No protections yet — request one above.</div>
        ) : (
          <div className="table-wrap">
            <table className="links">
              <thead>
                <tr><th>Protected value</th><th>Kind</th><th>Status</th><th>Requested</th><th /></tr>
              </thead>
              <tbody>
                {list.map((p) => (
                  <tr key={p.id}>
                    <td><strong>{p.value}</strong>{p.reviewNote && <div className="muted" style={{ fontSize: 12 }}>{p.reviewNote}</div>}</td>
                    <td><span className="muted">{p.kind}</span></td>
                    <td><StatusPill status={p.status} /></td>
                    <td><span className="muted" title={new Date(p.createdAt).toLocaleString()}>{new Date(p.createdAt).toLocaleDateString()}</span></td>
                    <td style={{ textAlign: "right" }}>
                      <button className="iconbtn danger" onClick={() => void withdraw(p.id)}>Withdraw</button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </>
  );
}
