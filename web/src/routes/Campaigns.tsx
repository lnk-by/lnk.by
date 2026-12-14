import { useCallback, useEffect, useState, type FormEvent } from "react";
import { useNavigate } from "react-router-dom";
import { api } from "../api/client";
import { SignInPrompt } from "../components/SignInPrompt";
import { useConfirm } from "../components/Confirm";
import { ensureActiveOrg } from "../lib/org";
import { useSession } from "../lib/useSession";
import { loadEntitlements } from "../lib/entitlements";
import { UpgradeButton } from "../components/Upgrade";
import type { Campaign, Entitlements } from "../api/types";

// One row: name (inline-editable), link count, created, actions. Kept self-contained so the
// coming per-campaign analytics view can drop an "Analytics →" action in here later.
function CampaignRow({
  c,
  links,
  onChanged,
  onDeleted,
}: {
  c: Campaign;
  links: number;
  onChanged: (c: Campaign) => void;
  onDeleted: (id: string) => void;
}) {
  const navigate = useNavigate();
  const confirm = useConfirm();
  const [editing, setEditing] = useState(false);
  const [name, setName] = useState(c.name);
  const [busy, setBusy] = useState<null | "save" | "del">(null);
  const [err, setErr] = useState<string | null>(null);

  async function save() {
    const n = name.trim();
    if (!n || n === c.name) {
      setEditing(false);
      setName(c.name);
      return;
    }
    setBusy("save");
    setErr(null);
    try {
      onChanged(await api.updateCampaign(c.id, { name: n, status: c.status }));
      setEditing(false);
    } catch (e) {
      setErr(e instanceof Error ? e.message : "Rename failed.");
    } finally {
      setBusy(null);
    }
  }

  async function del() {
    const ok = await confirm({
      title: "Delete campaign?",
      body: `“${c.name}” will be deleted. Its links are kept but un-grouped.`,
      confirmLabel: "Delete",
      danger: true,
    });
    if (!ok) return;
    setBusy("del");
    setErr(null);
    try {
      await api.deleteCampaign(c.id);
      onDeleted(c.id);
    } catch (e) {
      setErr(e instanceof Error ? e.message : "Delete failed.");
    } finally {
      setBusy(null);
    }
  }

  return (
    <tr>
      <td>
        {editing ? (
          <input
            className="inline-edit"
            autoFocus
            value={name}
            onChange={(e) => setName(e.target.value)}
            onKeyDown={(e) => e.key === "Enter" && void save()}
          />
        ) : (
          <strong>{c.name}</strong>
        )}
        {err && <div className="err" style={{ marginTop: 6 }}>{err}</div>}
      </td>
      <td><span className="clicks">{links.toLocaleString()}</span></td>
      <td>
        <span className="muted" title={new Date(c.createdAt).toLocaleString()}>
          {new Date(c.createdAt).toLocaleDateString()}
        </span>
      </td>
      <td>
        <div style={{ display: "flex", gap: 6, justifyContent: "flex-end" }}>
          {editing ? (
            <>
              <button className="iconbtn" disabled={busy !== null} onClick={() => void save()}>
                {busy === "save" ? "…" : "Save"}
              </button>
              <button className="iconbtn" onClick={() => { setEditing(false); setName(c.name); }}>Cancel</button>
            </>
          ) : (
            <>
              <button className="iconbtn" onClick={() => navigate(`/?campaign=${c.id}`)}>Links</button>
              <button className="iconbtn key" onClick={() => navigate(`/campaigns/${c.id}`)}>Analytics →</button>
              <button className="iconbtn" onClick={() => setEditing(true)}>Rename</button>
              <button className="iconbtn" disabled={busy !== null} onClick={() => void del()}>
                {busy === "del" ? "…" : "Delete"}
              </button>
            </>
          )}
        </div>
      </td>
    </tr>
  );
}

export default function Campaigns() {
  const { isLoggedIn } = useSession();
  const [campaigns, setCampaigns] = useState<Campaign[]>([]);
  const [counts, setCounts] = useState<Record<string, number>>({});
  const [ent, setEnt] = useState<Entitlements | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [query, setQuery] = useState("");
  const [newName, setNewName] = useState("");
  const [creating, setCreating] = useState(false);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      await ensureActiveOrg();
      const [camps, links, e] = await Promise.all([
        api.listCampaigns(),
        api.listShortURLs(),
        loadEntitlements(),
      ]);
      setCampaigns(camps);
      setEnt(e);
      const c: Record<string, number> = {};
      for (const l of links) if (l.campaignId) c[l.campaignId] = (c[l.campaignId] ?? 0) + 1;
      setCounts(c);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Failed to load campaigns.");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (isLoggedIn) void load();
    else setLoading(false);
  }, [isLoggedIn, load]);

  async function create(e: FormEvent) {
    e.preventDefault();
    const name = newName.trim();
    if (!name) return;
    setCreating(true);
    setError(null);
    try {
      const c = await api.createCampaign(name);
      setCampaigns((prev) => [c, ...prev]);
      setNewName("");
    } catch (e) {
      setError(e instanceof Error ? e.message : "Couldn't create the campaign.");
    } finally {
      setCreating(false);
    }
  }

  if (!isLoggedIn) {
    return (
      <>
        <div className="page-head"><h1>Campaigns</h1></div>
        <SignInPrompt note="Group your links into campaigns and track them together." />
      </>
    );
  }

  const max = ent ? ent.maxCampaigns : -1;
  const atCap = max >= 0 && campaigns.length >= max;
  const q = query.trim().toLowerCase();
  const visible = campaigns.filter((c) => !q || c.name.toLowerCase().includes(q));

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Campaigns</h1>
          <div className="sub">
            Group links to track them together. {max >= 0 ? `${campaigns.length} / ${max} used` : `${campaigns.length} active`}
          </div>
        </div>
      </div>

      <form className="card create" onSubmit={create}>
        <div className="create-row">
          <label className="field" aria-label="New campaign name">
            <span className="glyph">🎯</span>
            <input
              type="text"
              placeholder="New campaign name…"
              value={newName}
              onChange={(e) => setNewName(e.target.value)}
              disabled={atCap}
            />
          </label>
          {atCap ? (
            <UpgradeButton label="Upgrade for more" small={false} />
          ) : (
            <button className="btn btn-primary" disabled={creating}>
              {creating ? <span className="spinner" /> : "Create"}
            </button>
          )}
        </div>
        {atCap && (
          <div className="sched-hint">
            Your {ent?.name ?? "current"} plan allows {max} campaign{max === 1 ? "" : "s"}. Upgrade to add more.
          </div>
        )}
      </form>

      {error && <div className="err">{error}</div>}

      <div className="card">
        {loading ? (
          <div className="empty"><span className="spinner" /> Loading…</div>
        ) : campaigns.length === 0 ? (
          <div className="empty">No campaigns yet — create one above to group your links.</div>
        ) : (
          <>
            <div className="list-toolbar">
              <input
                className="search"
                type="search"
                placeholder="Search campaigns…"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
              />
              <span className="muted" style={{ fontSize: 13 }}>{visible.length} of {campaigns.length}</span>
            </div>
            <div className="table-wrap">
              <table className="links">
                <thead>
                  <tr><th>Campaign</th><th>Links</th><th>Created</th><th /></tr>
                </thead>
                <tbody>
                  {visible.map((c) => (
                    <CampaignRow
                      key={c.id}
                      c={c}
                      links={counts[c.id] ?? 0}
                      onChanged={(u) => setCampaigns((prev) => prev.map((x) => (x.id === u.id ? u : x)))}
                      onDeleted={(id) => setCampaigns((prev) => prev.filter((x) => x.id !== id))}
                    />
                  ))}
                </tbody>
              </table>
            </div>
            {visible.length === 0 && <div className="empty">No campaigns match “{query}”.</div>}
          </>
        )}
      </div>
    </>
  );
}
