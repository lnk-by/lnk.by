import { useCallback, useEffect, useState, type FormEvent } from "react";
import { useNavigate } from "react-router-dom";
import { api } from "../api/client";
import { SignInPrompt } from "../components/SignInPrompt";
import { useConfirm } from "../components/Confirm";
import { ensureActiveOrg } from "../lib/org";
import { useSession } from "../lib/useSession";
import { loadEntitlements } from "../lib/entitlements";
import { FullActions, UsageMeter, meterFull } from "../components/UsageMeter";
import { LimitNudge } from "../components/LimitNudge";
import { useUsage } from "../lib/useUsage";
import { OrgCell, OrgScopeSwitch, useOrgScope } from "../components/OrgScope";
import type { Campaign, Entitlements } from "../api/types";
import { fmtDate, fmtDateTime, fmtNum, t } from "../lib/i18n";

// One row: name (inline-editable), link count, created, actions. Kept self-contained so the
// coming per-campaign analytics view can drop an "Analytics →" action in here later.
function CampaignRow({
  c,
  links,
  onChanged,
  onDeleted,
  orgNames,
}: {
  c: Campaign;
  links: number;
  onChanged: (c: Campaign) => void;
  onDeleted: (id: string) => void;
  orgNames?: ReadonlyMap<string, string>; // set in the all-organizations view: shows the Organization column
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
      setErr(e instanceof Error ? e.message : t("Rename failed."));
    } finally {
      setBusy(null);
    }
  }

  async function del() {
    const ok = await confirm({
      title: t("Delete campaign?"),
      body: t("“{name}” will be deleted. Its links are kept but un-grouped.", { name: c.name }),
      confirmLabel: t("Delete"),
      danger: true,
    });
    if (!ok) return;
    setBusy("del");
    setErr(null);
    try {
      await api.deleteCampaign(c.id);
      onDeleted(c.id);
    } catch (e) {
      setErr(e instanceof Error ? e.message : t("Delete failed."));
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
      {orgNames && <td><OrgCell id={c.organizationId} names={orgNames} /></td>}
      <td><span className="clicks">{fmtNum(links)}</span></td>
      <td>
        <span className="muted" title={fmtDateTime(c.createdAt)}>
          {fmtDate(c.createdAt)}
        </span>
      </td>
      <td>
        <div style={{ display: "flex", gap: 6, justifyContent: "flex-end" }}>
          {editing ? (
            <>
              <button className="iconbtn" disabled={busy !== null} onClick={() => void save()}>
                {busy === "save" ? "…" : t("Save")}
              </button>
              <button className="iconbtn" onClick={() => { setEditing(false); setName(c.name); }}>{t("Cancel")}</button>
            </>
          ) : (
            <>
              <button className="iconbtn" onClick={() => navigate(`/?campaign=${c.id}${orgNames ? "&scope=all" : ""}`)}>{t("Links")}</button>
              <button className="iconbtn key" onClick={() => navigate(`/campaigns/${c.id}`)}>{t("Analytics →")}</button>
              <button className="iconbtn" onClick={() => setEditing(true)}>{t("Rename")}</button>
              <button className="iconbtn" disabled={busy !== null} onClick={() => void del()}>
                {busy === "del" ? "…" : t("Delete")}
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
  const usage = useUsage();
  const reloadUsage = usage.reload;
  const scope = useOrgScope();
  const { all, ready } = scope;

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      await ensureActiveOrg();
      const [camps, links, e] = await Promise.all([
        api.listCampaigns(all),
        api.listShortURLs(all),
        loadEntitlements(),
      ]);
      setCampaigns(camps);
      setEnt(e);
      const c: Record<string, number> = {};
      for (const l of links) if (l.campaignId) c[l.campaignId] = (c[l.campaignId] ?? 0) + 1;
      setCounts(c);
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Failed to load campaigns."));
    } finally {
      setLoading(false);
    }
  }, [all]);

  useEffect(() => {
    if (!isLoggedIn) setLoading(false);
    else if (ready) void load();
  }, [isLoggedIn, ready, load]);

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
      reloadUsage();
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't create the campaign."));
    } finally {
      setCreating(false);
    }
  }

  if (!isLoggedIn) {
    return (
      <>
        <div className="page-head"><h1>{t("Campaigns")}</h1></div>
        <SignInPrompt note={t("Group your links into campaigns and track them together.")} />
      </>
    );
  }

  const max = ent ? ent.maxCampaigns : -1;
  const atCap = usage.usage ? meterFull(usage, "maxCampaigns") : max >= 0 && campaigns.length >= max;
  const q = query.trim().toLowerCase();
  const visible = campaigns.filter((c) => !q || c.name.toLowerCase().includes(q));

  return (
    <>
      <div className="page-head">
        <div>
          <h1>{t("Campaigns")}</h1>
          <div className="sub">{t("Group links to track them together.")}</div>
        </div>
        <div className="right"><OrgScopeSwitch scope={scope} /></div>
      </div>

      {/* the plan meter is the active organization's: not shown over every organization's list */}
      {!all && <UsageMeter field="maxCampaigns" state={usage} />}

      <form className="card create" onSubmit={create}>
        <div className="create-row">
          <label className="field" aria-label={t("New campaign name")}>
            <span className="glyph">🎯</span>
            <input
              type="text"
              placeholder={t("New campaign name…")}
              value={newName}
              onChange={(e) => setNewName(e.target.value)}
              disabled={atCap}
            />
          </label>
          {atCap ? (
            <FullActions field="maxCampaigns" state={usage} />
          ) : (
            <button className="btn btn-primary" disabled={creating}>
              {creating ? <span className="spinner" /> : t("Create")}
            </button>
          )}
        </div>
        {atCap && (
          <div className="sched-hint">
            {ent?.name
              ? t("Your {plan} plan allows {count} campaigns. Upgrade to add more.", { plan: ent.name, count: max })
              : t("Your current plan allows {count} campaigns. Upgrade to add more.", { count: max })}
          </div>
        )}
      </form>

      {error && <div className="err">{error}</div>}
      <LimitNudge error={error} />

      <div className="card">
        {loading ? (
          <div className="empty"><span className="spinner" /> {t("Loading…")}</div>
        ) : campaigns.length === 0 ? (
          <div className="empty">{t("No campaigns yet — create one above to group your links.")}</div>
        ) : (
          <>
            <div className="list-toolbar">
              <input
                className="search"
                type="search"
                placeholder={t("Search campaigns…")}
                value={query}
                onChange={(e) => setQuery(e.target.value)}
              />
              <span className="muted" style={{ fontSize: 13 }}>{t("{shown} of {total}", { shown: visible.length, total: campaigns.length })}</span>
            </div>
            <div className="table-wrap">
              <table className="links">
                <thead>
                  <tr><th>{t("Campaign")}</th>{all && <th>{t("Organization")}</th>}<th>{t("Links")}</th><th>{t("Created")}</th><th /></tr>
                </thead>
                <tbody>
                  {visible.map((c) => (
                    <CampaignRow
                      key={c.id}
                      c={c}
                      links={counts[c.id] ?? 0}
                      orgNames={all ? scope.names : undefined}
                      onChanged={(u) => setCampaigns((prev) => prev.map((x) => (x.id === u.id ? u : x)))}
                      onDeleted={(id) => { setCampaigns((prev) => prev.filter((x) => x.id !== id)); reloadUsage(); }}
                    />
                  ))}
                </tbody>
              </table>
            </div>
            {visible.length === 0 && <div className="empty">{t("No campaigns match “{query}”.", { query })}</div>}
          </>
        )}
      </div>
    </>
  );
}
