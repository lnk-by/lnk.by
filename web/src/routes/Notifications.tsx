import { Fragment, useCallback, useEffect, useMemo, useState } from "react";
import { Link } from "react-router-dom";
import { api } from "../api/client";
import type {
  DeliveryStatus,
  NotificationDelivery,
  NotificationEventType,
  NotificationList,
  NotificationPreset,
  NotificationPresetInfo,
  NotificationPreview,
  NotificationSubscription,
  NotificationSubscriptionInput,
  NotificationTarget,
} from "../api/types";
import { SignInPrompt } from "../components/SignInPrompt";
import { useConfirm } from "../components/Confirm";
import { ensureActiveOrg } from "../lib/org";
import { session } from "../lib/session";
import { useSession } from "../lib/useSession";
import { useOverlayClose } from "../lib/useOverlayClose";
import { useEscape } from "../lib/useEscape";
import { fmtDateTime, t } from "../lib/i18n";
import { FullActions, UsageMeter } from "../components/UsageMeter";
import { LimitNudge } from "../components/LimitNudge";
import { useUsage } from "../lib/useUsage";

// Settings → Notifications: webhooks and chat messages (Slack, Teams, Telegram, Discord) on events of the
// active organization. Members see them and their delivery logs; admins manage them. docs/NOTIFICATIONS.md.

const MASKED = "••••••";
const msg = (e: unknown, fallback: string) => (e instanceof Error ? e.message : fallback);

const presetName = (p: string) =>
  ({ slack: "Slack", teams: "Microsoft Teams", telegram: "Telegram", discord: "Discord", generic: t("Webhook (JSON)") } as Record<string, string>)[p] ?? p;
const presetIcon = (p: string) => ({ slack: "💬", teams: "👥", telegram: "✈️", discord: "🎮", generic: "🪝" } as Record<string, string>)[p] ?? "🔔";

// Event types the user picks; notification.test is sent by the Send test button only.
const eventLabel = (type: string) =>
  ({
    "form.submitted": t("A form is submitted"),
    "link.created": t("A link is created"),
    "link.updated": t("A link is changed"),
    "link.deleted": t("A link is deleted"),
    "link.limit_reached": t("A link reaches its click limit"),
    "link.clicked": t("A link is clicked (batched)"),
    "link.down": t("A monitored link breaks (with the backup visitors get)"),
    "link.recovered": t("A broken link works again"),
    "system.alert": t("A system alert: a problem, a limit nearly reached, billing (also in the inbox)"),
    "request.created": t("A new request needs a decision (more capacity, a custom plan, an appeal)"),
    "request.commented": t("A comment on a request"),
    "request.decided": t("A request was approved, rejected or withdrawn"),
    "org.activity": t("Team, access or plan changes (members, roles, API tokens, plan)"),
    "notification.test": t("Test"),
  } as Record<string, string>)[type] ?? type;

const statusLabel = (s: string) =>
  ({ active: t("Active"), failing: t("Failing"), disabled: t("Disabled"), pending: t("Pending"), succeeded: t("Delivered"), failed: t("Failed"), cancelled: t("Cancelled") } as Record<string, string>)[s] ?? s;
const statusClass = (s: string) =>
  s === "active" || s === "succeeded" ? "pill-approved" : s === "failing" || s === "pending" ? "pill-pending" : "pill-rejected";

function StatusPill({ status, title }: { status: string; title?: string }) {
  return <span className={"pill " + statusClass(status)} title={title}>{statusLabel(status)}</span>;
}

// --- the simple filter: one condition over a field the chosen events share ---

type Family = "form" | "link" | "click" | "alert" | "activity";
const familyOf = (type: string): Family | null =>
  type === "form.submitted" ? "form" : type === "link.clicked" ? "click" : type === "org.activity" ? "activity" : type.startsWith("link.") ? "link" : type === "system.alert" ? "alert" : null;

const simpleFields = (f: Family): { path: string; label: string }[] =>
  f === "form"
    ? [{ path: "data.page.name", label: t("Page name") }]
    : f === "alert"
      ? [{ path: "data.severity", label: t("Severity (info, warning, problem)") }, { path: "data.key", label: t("Alert type (e.g. usage.full)") }]
      : f === "activity"
      ? [{ path: "data.action", label: t("Action (e.g. member.role_changed)") }, { path: "data.actor.email", label: t("By (email)") }, { path: "data.object.label", label: t("Object") }]
      : f === "link"
      ? [{ path: "data.link.key", label: t("Short code") }, { path: "data.link.campaignName", label: t("Campaign") }, { path: "data.link.target", label: t("Destination URL") }]
      : [
        { path: "data.key", label: t("Short code") },
        { path: "data.country", label: t("Country code") },
        { path: "data.device", label: t("Device") },
        { path: "data.qr", label: t("QR code") },
        { path: "data.utmSource", label: t("UTM source") },
        { path: "data.referrer", label: t("Referrer") },
      ];

type Op = "==" | "contains" | "startsWith";
const ops = (): { op: Op; label: string }[] => [
  { op: "==", label: t("is") },
  { op: "contains", label: t("contains") },
  { op: "startsWith", label: t("starts with") },
];

// CEL for one condition; has() keeps an absent optional field from being an error.
function simpleCEL(path: string, op: Op, value: string): string {
  if (!path || !value) return "";
  const lit = JSON.stringify(value);
  const cmp = op === "==" ? `${path} == ${lit}` : `${path}.${op}(${lit})`;
  return `has(${path}) && ${cmp}`;
}

function parseSimple(cel: string): { path: string; op: Op; value: string } | null {
  const m = /^has\(([\w.]+)\) && \1(?: == |\.(contains|startsWith)\()("(?:[^"\\]|\\.)*")\)?$/.exec(cel.trim());
  if (!m) return null;
  try {
    return { path: m[1], op: (m[2] as Op) ?? "==", value: JSON.parse(m[3]) as string };
  } catch {
    return null;
  }
}

// --- the page ---

export default function Notifications() {
  const { isLoggedIn } = useSession();
  const confirm = useConfirm();
  const [data, setData] = useState<NotificationList | null>(null);
  const [presets, setPresets] = useState<NotificationPresetInfo[]>([]);
  const [types, setTypes] = useState<NotificationEventType[]>([]);
  const [isAdmin, setIsAdmin] = useState(false);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [editing, setEditing] = useState<NotificationSubscription | "new" | null>(null);
  const [logOf, setLogOf] = useState<NotificationSubscription | null>(null);
  const [secret, setSecret] = useState<{ name: string; secret: string } | null>(null);
  const [testResult, setTestResult] = useState<{ id: string; d: NotificationDelivery } | null>(null);
  const [busy, setBusy] = useState<string | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      await ensureActiveOrg();
      const [list, p, ty, me] = await Promise.all([api.listNotifications(), api.notificationPresets(), api.notificationEventTypes(), api.me()]);
      setData(list);
      setPresets(p.presets);
      setTypes(ty.eventTypes);
      const oid = session.orgId;
      if (me.superadmin) setIsAdmin(true);
      else if (oid) {
        const members = await api.listMembers(oid).catch(() => []);
        setIsAdmin(members.some((m) => m.customerId === me.userId && m.role === "admin"));
      }
    } catch (e) {
      setError(msg(e, t("Failed to load notifications.")));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (isLoggedIn) void load();
    else setLoading(false);
  }, [isLoggedIn, load]);

  const limit = data?.limit ?? 0;
  const atLimit = data !== null && limit >= 0 && data.used >= limit;
  const meters = useUsage();
  const reloadMeters = meters.reload;
  const usedNow = data?.used;
  useEffect(() => {
    if (usedNow !== undefined) reloadMeters();
  }, [usedNow, reloadMeters]);
  const autoDisabled = data?.subscriptions.filter((s) => s.status === "disabled" && s.disabledReason) ?? [];

  async function remove(s: NotificationSubscription) {
    const ok = await confirm({
      title: t("Delete “{name}”?", { name: s.name }),
      body: t("Its delivery log is deleted too."),
      confirmLabel: t("Delete"),
      danger: true,
    });
    if (!ok) return;
    try {
      await api.deleteNotification(s.id);
      await load();
    } catch (e) {
      setError(msg(e, t("Couldn't delete the notification.")));
    }
  }

  async function test(s: NotificationSubscription) {
    setBusy(s.id);
    setError(null);
    try {
      setTestResult({ id: s.id, d: await api.testNotification(s.id) });
      await load();
    } catch (e) {
      setError(msg(e, t("Couldn't send the test.")));
    } finally {
      setBusy(null);
    }
  }

  async function rotate(s: NotificationSubscription) {
    const ok = await confirm({
      title: t("Replace the signing secret of “{name}”?", { name: s.name }),
      body: t("The old secret stops working at once: update the receiver with the new one."),
      confirmLabel: t("Replace"),
    });
    if (!ok) return;
    try {
      const r = await api.rotateNotificationSecret(s.id);
      setSecret({ name: s.name, secret: r.secret });
    } catch (e) {
      setError(msg(e, t("Couldn't replace the secret.")));
    }
  }

  async function enable(s: NotificationSubscription) {
    try {
      await api.updateNotification(s.id, { ...s, enabled: true });
      await load();
    } catch (e) {
      setError(msg(e, t("Couldn't enable the notification.")));
    }
  }

  if (!isLoggedIn) {
    return (
      <>
        <div className="page-head"><h1>{t("Notifications")}</h1></div>
        <SignInPrompt note={t("Get a message in Slack, Teams, Telegram or Discord, or call your own webhook, when something happens.")} />
      </>
    );
  }

  return (
    <>
      <div className="page-head">
        <div>
          <div className="crumbs"><Link to="/settings">{t("Settings")}</Link> ›</div>
          <h1>{t("Notifications")}</h1>
          <div className="sub">{t("Get a message in Slack, Teams, Telegram or Discord, or call your own webhook, when something happens.")}</div>
        </div>
        <div className="head-actions">
          {data && !meters.usage && <span className="muted">{limit < 0 ? t("{count} notifications", { count: data.used }) : t("{used} of {max}", { used: data.used, max: limit })}</span>}
          {isAdmin && (data && atLimit ? (
            <FullActions field="maxNotificationSubscriptions" state={meters} />
          ) : (
            <button className="btn btn-primary" disabled={!data} onClick={() => setEditing("new")}>{t("+ New notification")}</button>
          ))}
        </div>
      </div>
      <UsageMeter field="maxNotificationSubscriptions" state={meters} />

      {error && <div className="err">{error}</div>}
      <LimitNudge error={error} />
      {data && atLimit && isAdmin && (
        <div className="sched-hint" style={{ marginBottom: 12 }}>
          {limit === 0 ? t("Notifications aren't included in your plan.") : t("Your plan's limit is reached: delete a notification or upgrade the plan.")}
        </div>
      )}
      {autoDisabled.map((s) => (
        <div key={s.id} className="err" role="alert">
          {t("“{name}” was turned off after failing for days: {reason}", { name: s.name, reason: s.disabledReason ?? "" })}{" "}
          {isAdmin && <button className="linklike" onClick={() => void enable(s)}>{t("Turn on again")}</button>}
        </div>
      ))}
      {secret && <SecretCard name={secret.name} secret={secret.secret} onDone={() => setSecret(null)} />}

      <div className="card">
        {loading ? (
          <div className="empty"><span className="spinner" /> {t("Loading…")}</div>
        ) : !data || data.subscriptions.length === 0 ? (
          <div className="empty">{t("No notifications yet.")}</div>
        ) : (
          <div className="table-wrap">
            <table className="links">
              <thead>
                <tr>
                  <th>{t("Name")}</th>
                  <th>{t("Destination")}</th>
                  <th>{t("Events")}</th>
                  <th>{t("Status")}</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {data.subscriptions.map((s) => (
                  <tr key={s.id}>
                    <td>
                      <strong>{s.name}</strong>
                      {s.filter && <div className="muted mono small" dir="ltr" title={s.filter}>{t("only when:")} {s.filter.length > 60 ? s.filter.slice(0, 60) + "…" : s.filter}</div>}
                    </td>
                    <td>{presetIcon(s.preset)} {presetName(s.preset)}</td>
                    <td><span className="muted small">{s.eventTypes.map(eventLabel).join(", ")}</span></td>
                    <td>
                      <StatusPill status={s.status} title={s.disabledReason || (s.failingSince ? t("Failing since {time}", { time: fmtDateTime(s.failingSince) }) : undefined)} />
                      {testResult?.id === s.id && (
                        <div className="small" style={{ marginTop: 4 }}>
                          {testResult.d.status === "succeeded" ? t("Test delivered.") : t("Test failed: {error}", { error: testResult.d.lastError ?? statusLabel(testResult.d.status) })}
                        </div>
                      )}
                    </td>
                    <td style={{ textAlign: "end", whiteSpace: "nowrap" }}>
                      <button className="btn btn-ghost btn-sm" onClick={() => setLogOf(s)}>{t("Log")}</button>
                      {isAdmin && (
                        <>
                          <button className="btn btn-ghost btn-sm" disabled={busy === s.id} onClick={() => void test(s)}>{busy === s.id ? <span className="spinner" /> : t("Send test")}</button>
                          <button className="btn btn-ghost btn-sm" onClick={() => setEditing(s)}>{t("Edit")}</button>
                          {s.preset === "generic" && <button className="btn btn-ghost btn-sm" onClick={() => void rotate(s)}>{t("New secret")}</button>}
                          <button className="btn btn-ghost btn-sm" onClick={() => void remove(s)}>{t("Delete")}</button>
                        </>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>
      {!isAdmin && data && <div className="sched-hint">{t("Only organization admins can add or change notifications.")}</div>}

      {editing && (
        <NotificationWizard
          initial={editing === "new" ? null : editing}
          presets={presets}
          types={types}
          onClose={() => setEditing(null)}
          onSaved={(s) => {
            setEditing(null);
            if (s.secret) setSecret({ name: s.name, secret: s.secret });
            void load();
          }}
        />
      )}
      {logOf && <DeliveryLog sub={logOf} isAdmin={isAdmin} onClose={() => setLogOf(null)} />}
    </>
  );
}

function SecretCard({ name, secret, onDone }: { name: string; secret: string; onDone: () => void }) {
  const [copied, setCopied] = useState(false);
  return (
    <div className="card token-created" role="status">
      <strong>{t("Copy the signing secret of “{name}” now. You won't be able to see it again.", { name })}</strong>
      <div className="token-secret-row">
        <code className="token-secret" dir="ltr">{secret}</code>
        <button className="btn btn-ghost btn-sm" type="button" onClick={() => void navigator.clipboard?.writeText(secret).then(() => setCopied(true))}>{copied ? t("Copied") : t("Copy")}</button>
      </div>
      <div className="muted small">{t("Your receiver checks the Lnkby-Signature header with it: see docs/NOTIFICATIONS.md.")}</div>
      <button className="btn btn-ghost btn-sm" type="button" onClick={onDone}>{t("Done")}</button>
    </div>
  );
}

// --- the wizard: events → filter → destination → message → review ---

const STEPS = () => [t("Events"), t("Filter"), t("Destination"), t("Message"), t("Review")];

function NotificationWizard({
  initial,
  presets,
  types,
  onClose,
  onSaved,
}: {
  initial: NotificationSubscription | null;
  presets: NotificationPresetInfo[];
  types: NotificationEventType[];
  onClose: () => void;
  onSaved: (s: NotificationSubscription) => void;
}) {
  const overlay = useOverlayClose(onClose);
  useEscape(onClose);
  const [step, setStep] = useState(0);
  const [name, setName] = useState(initial?.name ?? "");
  const [enabled, setEnabled] = useState(initial?.enabled ?? true);
  const [events, setEvents] = useState<string[]>(initial?.eventTypes ?? ["form.submitted"]);
  const [filter, setFilter] = useState(initial?.filter ?? "");
  const [advanced, setAdvanced] = useState(!!initial?.filter && !parseSimple(initial.filter));
  const [preset, setPreset] = useState<NotificationPreset>(initial?.preset ?? "slack");
  const [target, setTarget] = useState<NotificationTarget>(initial?.target ?? {});
  const [headerText, setHeaderText] = useState(Object.entries(initial?.target.headers ?? {}).map(([k, v]) => `${k}: ${v}`).join("\n"));
  const [transform, setTransform] = useState(initial?.transform ?? "");
  const [sample, setSample] = useState(initial?.eventTypes[0] ?? "form.submitted");
  const [preview, setPreview] = useState<NotificationPreview | null>(null);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const pickable = types.filter((x) => x.type !== "notification.test");
  const families = useMemo(() => [...new Set(events.map(familyOf))], [events]);
  const family = families.length === 1 ? families[0] : null;
  const simple = parseSimple(filter) ?? { path: family ? simpleFields(family)[0].path : "", op: "==" as Op, value: "" };
  const presetInfo = presets.find((p) => p.id === preset);

  const headers = useMemo(() => {
    const out: Record<string, string> = {};
    headerText.split("\n").forEach((line) => {
      const i = line.indexOf(":");
      if (i > 0) out[line.slice(0, i).trim()] = line.slice(i + 1).trim();
    });
    return out;
  }, [headerText]);
  const fullTarget: NotificationTarget = preset === "generic" ? { url: target.url, method: target.method || "POST", headers } : preset === "telegram" ? { botToken: target.botToken, chatId: target.chatId } : { url: target.url };

  const input = (): NotificationSubscriptionInput => ({ name: name.trim(), enabled, eventTypes: events, filter: filter.trim(), preset, transform: transform.trim(), target: fullTarget });

  // the live preview (server-side: the real filter and jq), debounced
  useEffect(() => {
    if (step < 3) return;
    const id = setTimeout(() => {
      api.previewNotification({ eventType: events.includes(sample) ? sample : events[0], preset, transform, filter, target: fullTarget })
        .then(setPreview)
        .catch((e) => setPreview({ matches: false, error: msg(e, t("Preview failed.")) }));
    }, 350);
    return () => clearTimeout(id);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [step, preset, transform, filter, sample, events.join(","), target.url, target.method, target.chatId, headerText]);

  const stepOK = [
    events.length > 0,
    true,
    preset === "telegram" ? !!target.botToken && !!target.chatId : !!target.url,
    !preview?.error,
    !!name.trim(),
  ];

  async function save() {
    setSaving(true);
    setError(null);
    try {
      const s = initial ? await api.updateNotification(initial.id, input()) : await api.createNotification(input());
      onSaved(s);
    } catch (e) {
      setError(msg(e, t("Couldn't save the notification.")));
    } finally {
      setSaving(false);
    }
  }

  const toggleEvent = (type: string) => setEvents((ev) => (ev.includes(type) ? ev.filter((x) => x !== type) : [...ev, type]));

  return (
    <div className="modal-overlay" {...overlay}>
      <div className="modal wide-modal" role="dialog" aria-label={initial ? t("Edit notification") : t("New notification")}>
        <div className="modal-head">
          <div>
            <h2>{initial ? t("Edit notification") : t("New notification")}</h2>
            <div className="wizard-steps">
              {STEPS().map((label, i) => (
                <button key={label} type="button" className={"wizard-step" + (i === step ? " on" : "")} disabled={i > step && !stepOK.slice(0, i).every(Boolean)} onClick={() => setStep(i)}>
                  {i + 1}. {label}
                </button>
              ))}
            </div>
          </div>
          <button className="iconbtn" onClick={onClose} aria-label={t("Close")}>✕</button>
        </div>

        <div className="modal-body">
          {error && <div className="err">{error}</div>}

          {step === 0 && (
            <fieldset className="plain">
              <legend>{t("Send a notification when…")}</legend>
              {pickable.map((x) => (
                <label key={x.type} className="check-row">
                  <input type="checkbox" checked={events.includes(x.type)} onChange={() => toggleEvent(x.type)} />
                  <span>{eventLabel(x.type)}</span> <code className="muted small" dir="ltr">{x.type}</code>
                </label>
              ))}
              {events.includes("link.clicked") && <div className="sched-hint">{t("Clicks are collected for a minute and sent together, up to 100 in one message. Bots are left out.")}</div>}
            </fieldset>
          )}

          {step === 1 && (
            <div>
              <div className="seg">
                <button type="button" aria-pressed={!advanced} disabled={!family} onClick={() => { setAdvanced(false); setFilter(""); }}>{t("Simple")}</button>
                <button type="button" aria-pressed={advanced} onClick={() => setAdvanced(true)}>{t("CEL expression")}</button>
              </div>
              {!advanced && family ? (
                <div className="create-row" style={{ marginTop: 12 }}>
                  <span>{t("Only when")}</span>
                  <select className="filter-select" value={simple.path} onChange={(e) => setFilter(simpleCEL(e.target.value, simple.op, simple.value))}>
                    {simpleFields(family).map((f) => <option key={f.path} value={f.path}>{f.label}</option>)}
                  </select>
                  <select className="filter-select" value={simple.op} onChange={(e) => setFilter(simpleCEL(simple.path, e.target.value as Op, simple.value))}>
                    {ops().map((o) => <option key={o.op} value={o.op}>{o.label}</option>)}
                  </select>
                  <input type="text" placeholder={t("value (blank = every event)")} value={simple.value} onChange={(e) => setFilter(simpleCEL(simple.path, simple.op, e.target.value))} />
                </div>
              ) : (
                <>
                  <textarea className="code-area" dir="ltr" rows={4} spellCheck={false} placeholder={'data.page.name == "Contact" && data.submission.fields.email.endsWith("@example.com")'} value={filter} onChange={(e) => setFilter(e.target.value)} />
                  <div className="sched-hint">
                    {t("CEL over event (the envelope) and data (its data). Blank = every event. For clicks, data is one click.")}
                  </div>
                </>
              )}
              {!family && !advanced && <div className="sched-hint">{t("The chosen events have different data: write a CEL expression.")}</div>}
              {filter && <div className="muted small mono" dir="ltr" style={{ marginTop: 8 }}>{filter}</div>}
            </div>
          )}

          {step === 2 && (
            <div className="form-grid">
              <label className="field-row">
                <span>{t("Send to")}</span>
                <select value={preset} onChange={(e) => { setPreset(e.target.value as NotificationPreset); setTransform(""); }}>
                  {presets.map((p) => <option key={p.id} value={p.id}>{presetIcon(p.id)} {presetName(p.id)}</option>)}
                </select>
              </label>
              {preset !== "telegram" && (
                <label className="field-row">
                  <span>{preset === "generic" ? t("URL") : t("Webhook URL")}</span>
                  <input type="url" dir="ltr" value={target.url ?? ""} placeholder={preset === "slack" ? "https://hooks.slack.com/services/…" : preset === "discord" ? "https://discord.com/api/webhooks/…" : preset === "teams" ? "https://….logic.azure.com/workflows/…" : "https://example.com/hooks/lnkby"} onChange={(e) => setTarget({ ...target, url: e.target.value })} />
                </label>
              )}
              {preset === "generic" && (
                <>
                  <label className="field-row">
                    <span>{t("Method")}</span>
                    <select value={target.method || "POST"} onChange={(e) => setTarget({ ...target, method: e.target.value })}>
                      {["POST", "PUT", "PATCH"].map((m) => <option key={m}>{m}</option>)}
                    </select>
                  </label>
                  <label className="field-row top">
                    <span>{t("Headers (one per line, Key: Value)")}</span>
                    <textarea dir="ltr" rows={3} value={headerText} placeholder="Authorization: Bearer …" onChange={(e) => setHeaderText(e.target.value)} />
                  </label>
                  <div className="sched-hint">{t("Every request is signed (Lnkby-Signature); the secret is shown once, after saving.")}</div>
                </>
              )}
              {preset === "telegram" && (
                <>
                  <label className="field-row">
                    <span>{t("Bot token")}</span>
                    <input type="text" dir="ltr" autoComplete="off" value={target.botToken ?? ""} placeholder="123456789:AA…" onChange={(e) => setTarget({ ...target, botToken: e.target.value })} />
                  </label>
                  <label className="field-row">
                    <span>{t("Chat ID")}</span>
                    <input type="text" dir="ltr" value={target.chatId ?? ""} placeholder="-1001234567890 / @channel" onChange={(e) => setTarget({ ...target, chatId: e.target.value })} />
                  </label>
                  <div className="sched-hint">{t("Create a bot with @BotFather, add it to the chat, and use the chat's ID.")}</div>
                </>
              )}
              {preset === "teams" && <div className="sched-hint">{t("In Teams, add the “Post to a channel when a webhook request is received” workflow and paste its URL.")}</div>}
              {initial && <div className="sched-hint">{t("Saved secrets are shown as {masked}: leave them as they are to keep them.", { masked: MASKED })}</div>}
            </div>
          )}

          {step === 3 && (
            <div className="wizard-split">
              <div>
                <div className="create-row">
                  <span className="muted small">{t("Message (jq)")}</span>
                  {!transform ? (
                    <button type="button" className="btn btn-ghost btn-sm" onClick={() => setTransform(presetInfo?.template ?? "")}>{t("Customize")}</button>
                  ) : (
                    <button type="button" className="btn btn-ghost btn-sm" onClick={() => setTransform("")}>{t("Use the standard message")}</button>
                  )}
                </div>
                {transform ? (
                  <textarea className="code-area" dir="ltr" rows={16} spellCheck={false} value={transform} onChange={(e) => setTransform(e.target.value)} />
                ) : (
                  <div className="muted small">{t("The standard {destination} message, in English.", { destination: presetName(preset) })}</div>
                )}
                <div className="sched-hint">{t("jq turns the event (input .) into the request body. $target and $subscription are available, and helpers like lnk_message.")}</div>
              </div>
              <div>
                <div className="create-row">
                  <span className="muted small">{t("Preview with a sample")}</span>
                  <select className="filter-select" value={sample} onChange={(e) => setSample(e.target.value)}>
                    {events.map((e) => <option key={e} value={e}>{eventLabel(e)}</option>)}
                  </select>
                </div>
                <PreviewBox p={preview} />
              </div>
            </div>
          )}

          {step === 4 && (
            <div className="form-grid">
              <label className="field-row">
                <span>{t("Name")}</span>
                <input type="text" maxLength={128} value={name} placeholder={t("e.g. New leads to #sales")} onChange={(e) => setName(e.target.value)} />
              </label>
              <label className="check-row">
                <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
                <span>{t("On")}</span>
              </label>
              <div className="muted small">
                {presetIcon(preset)} {presetName(preset)} · {events.map(eventLabel).join(", ")}
                {filter && <> · <span className="mono" dir="ltr">{filter}</span></>}
              </div>
              <div className="sched-hint">{t("After saving, use Send test to check the destination.")}</div>
            </div>
          )}
        </div>

        <div className="modal-foot">
          {step > 0 && <button className="btn btn-ghost" onClick={() => setStep(step - 1)}>{t("Back")}</button>}
          <span style={{ flex: 1 }} />
          {step < 4 ? (
            <button className="btn btn-primary" disabled={!stepOK[step]} onClick={() => setStep(step + 1)}>{t("Next")}</button>
          ) : (
            <button className="btn btn-primary" disabled={saving || !stepOK.every(Boolean)} onClick={() => void save()}>{saving ? <span className="spinner" /> : t("Save")}</button>
          )}
        </div>
      </div>
    </div>
  );
}

function PreviewBox({ p }: { p: NotificationPreview | null }) {
  if (!p) return <div className="empty"><span className="spinner" /></div>;
  return (
    <div className="preview-box">
      {p.error ? (
        <div className="err">{p.error}</div>
      ) : (
        <div className="small" style={{ marginBottom: 6 }}>
          {p.matches ? t("The filter lets this sample through.") : t("The filter stops this sample: nothing would be sent.")}
        </div>
      )}
      {p.method && <div className="mono small" dir="ltr">{p.method} {p.url}</div>}
      {p.headers && Object.keys(p.headers).length > 0 && (
        <div className="mono small muted" dir="ltr">{Object.entries(p.headers).map(([k, v]) => <div key={k}>{k}: {v}</div>)}</div>
      )}
      {p.output !== undefined && <pre className="code-out" dir="ltr">{JSON.stringify(p.output, null, 2)}</pre>}
    </div>
  );
}

// --- the delivery log ---

function DeliveryLog({ sub, isAdmin, onClose }: { sub: NotificationSubscription; isAdmin: boolean; onClose: () => void }) {
  const overlay = useOverlayClose(onClose);
  useEscape(onClose);
  const [rows, setRows] = useState<NotificationDelivery[]>([]);
  const [status, setStatus] = useState<DeliveryStatus | "">("");
  const [open, setOpen] = useState<NotificationDelivery | null>(null);
  const [loading, setLoading] = useState(true);
  const [more, setMore] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(async (before?: string) => {
    setLoading(true);
    setError(null);
    try {
      const r = await api.notificationDeliveries(sub.id, status || undefined, before);
      setRows((prev) => (before ? [...prev, ...r.deliveries] : r.deliveries));
      setMore(r.deliveries.length === 50);
    } catch (e) {
      setError(msg(e, t("Failed to load the log.")));
    } finally {
      setLoading(false);
    }
  }, [sub.id, status]);

  useEffect(() => { void load(); }, [load]);

  async function show(d: NotificationDelivery) {
    if (open?.id === d.id) return setOpen(null);
    try {
      setOpen(await api.notificationDelivery(d.id));
    } catch (e) {
      setError(msg(e, t("Failed to load the delivery.")));
    }
  }

  async function retry(d: NotificationDelivery) {
    try {
      const n = await api.retryNotificationDelivery(d.id);
      setRows((rs) => rs.map((r) => (r.id === n.id ? n : r)));
    } catch (e) {
      setError(msg(e, t("Couldn't retry.")));
    }
  }

  return (
    <div className="modal-overlay" {...overlay}>
      <div className="modal wide-modal" role="dialog" aria-label={t("Delivery log")}>
        <div className="modal-head">
          <div>
            <h2>{t("Delivery log: {name}", { name: sub.name })}</h2>
            <div className="sub">{t("Kept for 30 days. Failed deliveries are retried after 1m, 5m, 30m, 2h, 6h and 12h.")}</div>
          </div>
          <button className="iconbtn" onClick={onClose} aria-label={t("Close")}>✕</button>
        </div>
        <div className="modal-body">
          {error && <div className="err">{error}</div>}
          <div className="toolbar-row">
            <select className="filter-select" value={status} onChange={(e) => setStatus(e.target.value as DeliveryStatus | "")} aria-label={t("Status")}>
              <option value="">{t("All")}</option>
              {(["pending", "succeeded", "failed", "cancelled"] as const).map((s) => <option key={s} value={s}>{statusLabel(s)}</option>)}
            </select>
            <button className="btn btn-ghost btn-sm" onClick={() => void load()}>{t("Refresh")}</button>
          </div>
          {rows.length === 0 ? (
            <div className="empty">{loading ? <><span className="spinner" /> {t("Loading…")}</> : t("Nothing sent yet.")}</div>
          ) : (
            <div className="table-wrap">
              <table className="links">
                <thead>
                  <tr>
                    <th>{t("Time")}</th>
                    <th>{t("Event")}</th>
                    <th>{t("Status")}</th>
                    <th>{t("Attempts")}</th>
                    <th>{t("Response")}</th>
                    <th />
                  </tr>
                </thead>
                <tbody>
                  {rows.map((d) => (
                    <Fragment key={d.id}>
                      <tr className="clickable" onClick={() => void show(d)}>
                        <td><span className="muted">{fmtDateTime(d.createdAt)}</span></td>
                        <td>{eventLabel(d.eventType)}{d.eventCount > 1 && <span className="muted"> ×{d.eventCount}</span>}</td>
                        <td>
                          <StatusPill status={d.status} />
                          {d.status === "pending" && d.nextAttemptAt && d.attempts > 0 && <div className="muted small">{t("next try {time}", { time: fmtDateTime(d.nextAttemptAt) })}</div>}
                        </td>
                        <td>{d.attempts}</td>
                        <td className="cell-wrap"><span className="muted small">{d.lastStatusCode ? `HTTP ${d.lastStatusCode}` : ""} {d.lastError ?? ""}{d.durationMs != null ? ` · ${d.durationMs} ms` : ""}</span></td>
                        <td style={{ textAlign: "end" }}>
                          {isAdmin && (d.status === "failed" || d.status === "cancelled") && (
                            <button className="btn btn-ghost btn-sm" onClick={(e) => { e.stopPropagation(); void retry(d); }}>{t("Retry")}</button>
                          )}
                        </td>
                      </tr>
                      {open?.id === d.id && (
                        <tr>
                          <td colSpan={6}>
                            {open.responseExcerpt && <><div className="muted small">{t("Response")}</div><pre className="code-out" dir="ltr">{open.responseExcerpt}</pre></>}
                            <div className="muted small">{t("Event")}</div>
                            <pre className="code-out" dir="ltr">{JSON.stringify(open.event, null, 2)}</pre>
                          </td>
                        </tr>
                      )}
                    </Fragment>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          {more && <button className="btn btn-ghost btn-sm" disabled={loading} onClick={() => void load(rows[rows.length - 1].createdAt)}>{t("Load more")}</button>}
        </div>
      </div>
    </div>
  );
}
