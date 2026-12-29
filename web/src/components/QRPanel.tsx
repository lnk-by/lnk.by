import { useEffect, useRef, useState, type ChangeEvent } from "react";
import QRCodeStyling from "qr-code-styling";
import { api } from "../api/client";
import type { QRCode } from "../api/types";
import { useEscape } from "../lib/useEscape";
import { fmtNum, t } from "../lib/i18n";
import { BonusHint, UpgradeOrInvite } from "./Upgrade";

type DotType = "square" | "rounded" | "dots" | "classy" | "extra-rounded";
type CornerType = "square" | "dot" | "extra-rounded";

interface QRDesign {
  dotStyle: DotType;
  cornerStyle: CornerType;
  fg: string;
  fg2: string;
  gradient: boolean;
  bg: string;
  transparent: boolean;
  logo: string; // data URL, "" = none
  frame: boolean;
  caption: string;
  frameColor: string;
}

// a function, not a constant: the caption default is translated in the current UI language
const defaults = (): QRDesign => ({
  dotStyle: "rounded",
  cornerStyle: "extra-rounded",
  fg: "#000000",
  fg2: "#333333",
  gradient: false,
  bg: "#ffffff",
  transparent: false,
  logo: "",
  frame: false,
  caption: t("Scan me"),
  frameColor: "#000000",
});

const RENDER = 1000; // QR rendered large so downloads are crisp; CSS scales the on-screen preview

function qrOptions(url: string, d: QRDesign) {
  const dots = d.gradient
    ? { type: d.dotStyle, gradient: { type: "linear" as const, rotation: 0.78, colorStops: [{ offset: 0, color: d.fg }, { offset: 1, color: d.fg2 }] } }
    : { type: d.dotStyle, color: d.fg };
  return {
    width: RENDER,
    height: RENDER,
    data: url,
    margin: 40, // quiet zone — required for scanning
    qrOptions: { errorCorrectionLevel: (d.logo ? "H" : "Q") as "H" | "Q" },
    dotsOptions: dots,
    backgroundOptions: { color: d.transparent && !d.frame ? "transparent" : d.bg },
    cornersSquareOptions: { type: d.cornerStyle, color: d.fg },
    cornersDotOptions: { color: d.fg },
    image: d.logo || undefined,
    imageOptions: { margin: 16, imageSize: 0.22, crossOrigin: "anonymous" },
  };
}

// --- contrast guardrail: a QR needs strong foreground/background contrast to scan ---
function lum(hex: string): number {
  const m = /^#?([0-9a-f]{6})$/i.exec(hex.trim());
  if (!m) return 0;
  const n = parseInt(m[1], 16);
  const ch = [(n >> 16) & 255, (n >> 8) & 255, n & 255].map((v) => {
    const c = v / 255;
    return c <= 0.03928 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4);
  });
  return 0.2126 * ch[0] + 0.7152 * ch[1] + 0.0722 * ch[2];
}
function contrast(a: string, b: string): number {
  return (Math.max(lum(a), lum(b)) + 0.05) / (Math.min(lum(a), lum(b)) + 0.05);
}
const idealText = (bg: string) => (lum(bg) > 0.4 ? "#15171c" : "#ffffff");

// Composite the QR image into the preview canvas, with an optional frame + caption.
function drawComposite(canvas: HTMLCanvasElement, qr: CanvasImageSource, d: QRDesign) {
  const border = d.frame ? 22 : 0;
  const pad = d.frame ? 64 : 0;
  const cap = d.frame ? d.caption.trim() : "";
  const capH = cap ? 150 : 0;
  const panel = RENDER + pad * 2;
  const W = panel + border * 2;
  const H = panel + border * 2 + capH;
  canvas.width = W;
  canvas.height = H;
  const ctx = canvas.getContext("2d");
  if (!ctx) return;
  ctx.clearRect(0, 0, W, H);

  const rrect = (x: number, y: number, w: number, h: number, r: number) => {
    ctx.beginPath();
    if (ctx.roundRect) ctx.roundRect(x, y, w, h, r);
    else ctx.rect(x, y, w, h);
    ctx.closePath();
  };

  if (d.frame) {
    rrect(0, 0, W, H, 52);
    ctx.fillStyle = d.frameColor;
    ctx.fill();
    rrect(border, border, panel, panel, 34);
    ctx.fillStyle = d.transparent ? "#ffffff" : d.bg;
    ctx.fill();
  }
  ctx.drawImage(qr, border + pad, border + pad, RENDER, RENDER);
  if (cap) {
    ctx.fillStyle = idealText(d.frameColor);
    ctx.font = `700 ${Math.round(capH * 0.44)}px system-ui, -apple-system, sans-serif`;
    ctx.textAlign = "center";
    ctx.textBaseline = "middle";
    ctx.fillText(cap, W / 2, border + panel + capH / 2);
  }
}

function saveBlob(blob: Blob | null, filename: string) {
  if (!blob) return;
  const u = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = u;
  a.download = filename;
  a.click();
  URL.revokeObjectURL(u);
}

const dotStyles = (): { value: DotType; label: string }[] => [
  { value: "square", label: t("Square") },
  { value: "rounded", label: t("Rounded") },
  { value: "dots", label: t("Dots") },
  { value: "classy", label: t("Classy") },
  { value: "extra-rounded", label: t("Extra rounded") },
];
const cornerStyles = (): { value: CornerType; label: string }[] => [
  { value: "square", label: t("Square") },
  { value: "extra-rounded", label: t("Extra rounded") },
  { value: "dot", label: t("Dot") },
];

export function QRPanel({ url, shortKey, orgId, canBrand, maxCodes = 1, customRefs = false, onClose }: {
  url: string;
  shortKey: string;
  /** the link's organization when it isn't the active one (the referral link) */
  orgId?: string;
  canBrand: boolean;
  /** the plan's QR codes per link (-1 = unlimited) */
  maxCodes?: number;
  /** the plan lets the user choose a code's ref (otherwise refs are qr, qr-2, …) */
  customRefs?: boolean;
  onClose: () => void;
}) {
  useEscape(onClose);
  const [design, setDesign] = useState<QRDesign>(defaults);
  const [codes, setCodes] = useState<QRCode[] | null>(null);
  const [active, setActive] = useState<string | null>(null); // ref of the code being edited
  const [scans, setScans] = useState<Record<string, number>>({});
  const [scansLocked, setScansLocked] = useState(false); // the plan has no breakdowns: per-code scans are a tease
  const [saved, setSaved] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [newName, setNewName] = useState("");
  const [newRef, setNewRef] = useState("");
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const qrRef = useRef<QRCodeStyling | null>(null);

  // Each code encodes <short url>?qr=<ref>, so its scans are counted separately. A link without codes
  // yet shows its plain URL until the first design is saved (which creates code "qr").
  const code = codes?.find((c) => c.ref === active) ?? null;
  const encoded = code ? `${url}${url.includes("?") ? "&" : "?"}qr=${encodeURIComponent(code.ref)}` : url;
  const unlimited = maxCodes < 0;
  const atLimit = !unlimited && (codes?.length ?? 0) >= maxCodes;
  const fileBase = `qr-${shortKey}${code ? `-${code.ref}` : ""}`;

  useEffect(() => {
    let alive = true;
    api
      .listQRCodes(shortKey, orgId)
      .then((list) => {
        if (!alive) return;
        setCodes(list);
        setActive(list[0]?.ref ?? null);
      })
      .catch(() => alive && setCodes([]));
    // scans per code over the last year (needs the plan's breakdowns; otherwise shown locked)
    const to = new Date().toISOString().slice(0, 10);
    const from = new Date(Date.now() - 364 * 86_400_000).toISOString().slice(0, 10);
    api
      .statsSummary({ keys: [shortKey], from, to, tz: "UTC", top: 1, orgId })
      .then((s) => {
        if (!alive) return;
        setScans(s.dims?.qr ?? {});
        setScansLocked(!s.dims);
      })
      .catch(() => {});
    return () => { alive = false; };
  }, [shortKey, orgId]);

  // switching codes loads that code's design
  useEffect(() => {
    setDesign({ ...defaults(), ...((code?.config ?? {}) as Partial<QRDesign>) });
  }, [code?.id]); // only when the selected code changes, not on every list refresh

  useEffect(() => {
    qrRef.current = new QRCodeStyling(qrOptions(encoded, defaults()));
  }, [encoded]);

  // re-render the QR and composite it (with frame/caption) into the preview canvas
  useEffect(() => {
    let cancelled = false;
    setSaved(false);
    const qr = qrRef.current;
    if (!qr) return;
    qr.update(qrOptions(encoded, design));
    (async () => {
      try {
        const blob = await qr.getRawData("png");
        if (cancelled || !blob || !canvasRef.current) return;
        const img = await createImageBitmap(blob);
        if (cancelled || !canvasRef.current) return;
        drawComposite(canvasRef.current, img, design);
      } catch {
        /* preview will just stay stale */
      }
    })();
    return () => { cancelled = true; };
  }, [encoded, design]);

  async function addCode() {
    const ref = customRefs ? newRef.trim() : "";
    if (ref && !/^[a-z0-9][a-z0-9-]{0,31}$/.test(ref)) {
      setError(t("A ref is 1–32 characters: lowercase Latin letters, digits and '-', not starting with '-'."));
      return;
    }
    setBusy(true);
    setError(null);
    try {
      const c = await api.createQRCode(shortKey, { name: newName.trim() || t("QR code {n}", { n: String((codes?.length ?? 0) + 1) }), ref: ref || undefined, config: design }, orgId);
      setCodes((cs) => [...(cs ?? []), c]);
      setActive(c.ref);
      setNewName("");
      setNewRef("");
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't add the QR code."));
    } finally {
      setBusy(false);
    }
  }

  async function renameCode(c: QRCode) {
    const name = window.prompt(t("Name of this QR code (where it's printed, e.g. “Spring flyer”)"), c.name);
    if (name === null || name.trim() === c.name) return;
    try {
      const u = await api.updateQRCode(shortKey, c.ref, { name: name.trim() }, orgId);
      setCodes((cs) => cs?.map((x) => (x.ref === u.ref ? u : x)) ?? null);
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't rename the QR code."));
    }
  }

  async function deleteCode(c: QRCode) {
    if (!window.confirm(t("Delete QR code “{name}”? Printed copies will still open the link, but their scans will count as an unregistered code.", { name: c.name || c.ref }))) return;
    try {
      await api.deleteQRCode(shortKey, c.ref, orgId);
      const rest = (codes ?? []).filter((x) => x.ref !== c.ref);
      setCodes(rest);
      if (active === c.ref) setActive(rest[0]?.ref ?? null);
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't delete the QR code."));
    }
  }

  function set<K extends keyof QRDesign>(k: K, v: QRDesign[K]) {
    setDesign((d) => ({ ...d, [k]: v }));
  }

  function onLogo(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file) return;
    const reader = new FileReader();
    reader.onload = () => set("logo", String(reader.result));
    reader.readAsDataURL(file);
  }

  function downloadRaster(ext: "png" | "jpeg") {
    const canvas = canvasRef.current;
    if (!canvas) return;
    if (ext === "jpeg") {
      // JPEG has no transparency — flatten on white first
      const flat = document.createElement("canvas");
      flat.width = canvas.width;
      flat.height = canvas.height;
      const tc = flat.getContext("2d");
      if (tc) {
        tc.fillStyle = "#ffffff";
        tc.fillRect(0, 0, flat.width, flat.height);
        tc.drawImage(canvas, 0, 0);
      }
      flat.toBlob((b) => saveBlob(b, `${fileBase}.jpg`), "image/jpeg", 0.92);
    } else {
      canvas.toBlob((b) => saveBlob(b, `${fileBase}.png`), "image/png");
    }
  }

  function downloadSVG() {
    // unframed → native vector SVG; framed → the composite embedded in an SVG
    if (!design.frame) {
      void qrRef.current?.download({ name: fileBase, extension: "svg" });
      return;
    }
    const canvas = canvasRef.current;
    if (!canvas) return;
    const data = canvas.toDataURL("image/png");
    const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="${canvas.width}" height="${canvas.height}" viewBox="0 0 ${canvas.width} ${canvas.height}"><image href="${data}" width="${canvas.width}" height="${canvas.height}"/></svg>`;
    saveBlob(new Blob([svg], { type: "image/svg+xml" }), `${fileBase}.svg`);
  }

  function printQR() {
    const canvas = canvasRef.current;
    if (!canvas) return;
    const data = canvas.toDataURL("image/png");
    const w = window.open("", "_blank");
    if (!w) return;
    w.document.write(
      `<!doctype html><title>QR</title><style>body{margin:0;height:100vh;display:flex;flex-direction:column;align-items:center;justify-content:center;font-family:system-ui,sans-serif}img{width:340px;max-width:70vw}p{margin-top:18px;color:#555;font-size:14px}</style>` +
        `<img src="${data}"><p>${encoded}</p><script>onload=function(){print()}<\/script>`,
    );
    w.document.close();
  }

  async function save() {
    setBusy(true);
    setError(null);
    try {
      if (code) {
        const u = await api.updateQRCode(shortKey, code.ref, { config: design }, orgId);
        setCodes((cs) => cs?.map((x) => (x.ref === u.ref ? u : x)) ?? null);
      } else {
        // the link's first code
        const c = await api.createQRCode(shortKey, { name: t("QR code"), ref: "qr", config: design }, orgId);
        setCodes([c]);
        setActive(c.ref);
      }
      setSaved(true);
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't save the design."));
    } finally {
      setBusy(false);
    }
  }

  const lowContrast = !design.transparent && contrast(design.fg, design.bg) < 2.2;

  return (
    <div className="modal-overlay" onClick={onClose}>
      <div className="modal qr-modal" onClick={(e) => e.stopPropagation()}>
        <div className="modal-head">
          <h2 style={{ fontSize: 16 }}>{t("QR code")}</h2>
          <button className="iconbtn" onClick={onClose} aria-label={t("Close")}>✕</button>
        </div>

        <div className="qr-codes">
          <div className="qr-codes-head">
            <strong>{t("QR codes of this link")}</strong>
            <span className="muted">
              {codes ? (unlimited ? fmtNum(codes.length) : t("{used} of {max}", { used: codes.length, max: maxCodes })) : "…"} · {t("each one is counted separately in Analytics")}
            </span>
          </div>
          {codes && codes.length > 0 && (
            <div className="qr-code-list" role="listbox" aria-label={t("QR codes")}>
              {codes.map((c) => (
                <div key={c.ref} role="option" aria-selected={c.ref === active} className={`qr-code-item${c.ref === active ? " on" : ""}`} onClick={() => setActive(c.ref)}>
                  <span className="qr-code-name">{c.name || c.ref}</span>
                  <span className="mono muted" dir="ltr">?qr={c.ref}</span>
                  {scans[c.ref] !== undefined && <span className="muted">{t("{count} scans", { count: scans[c.ref] })}</span>}
                  {scansLocked && <span className="qr-lock" title={t("Scans per QR code are available on a higher plan")}>🔒 {t("scans")}</span>}
                  <button className="iconbtn" title={t("Rename")} onClick={(e) => { e.stopPropagation(); void renameCode(c); }}>✎</button>
                  <button className="iconbtn" title={t("Delete")} onClick={(e) => { e.stopPropagation(); void deleteCode(c); }}>✕</button>
                </div>
              ))}
            </div>
          )}
          {codes && codes.length > 0 && (
            <div className="qr-code-add">
              <input className="fld-input" placeholder={t("New code's name, e.g. Poster")} value={newName} disabled={atLimit} onChange={(e) => setNewName(e.target.value)} />
              {customRefs && (
                <input className="fld-input mono" dir="ltr" style={{ maxWidth: 170 }} placeholder={t("ref (optional)")} value={newRef} disabled={atLimit}
                  title={t("Goes into the code as ?qr=<ref>, e.g. poster. Leave it empty to make it from the name.")}
                  onChange={(e) => setNewRef(e.target.value.toLowerCase().replace(/\s+/g, "-"))} />
              )}
              <button className="btn btn-ghost btn-sm" disabled={busy || atLimit} onClick={() => void addCode()}
                title={atLimit ? t("Your plan allows {count} QR codes per link", { count: maxCodes }) : t("Adds a code with the current design")}>
                {t("+ Add QR code")}
              </button>
              {atLimit && <span className="muted" style={{ fontSize: 12 }}>{t("Plan limit reached — upgrade for more codes per link.")}</span>}
              {atLimit && <UpgradeOrInvite field="maxQRCodesPerLink" />}
              {!atLimit && !customRefs && <span className="muted" style={{ fontSize: 12 }}>{t("Refs are numbered for you (qr-2, qr-3, …). Choosing your own is in paid plans.")}</span>}
              {!atLimit && !customRefs && <BonusHint field="customQRRefs" />}
            </div>
          )}
          {codes && codes.length === 0 && (
            <div className="muted" style={{ fontSize: 12.5 }}>{t("Save the design to create this link's first QR code; its scans are then tracked separately from clicks.")}</div>
          )}
        </div>

        <div className="qr-body">
          <div className="qr-preview">
            <div className="qr-canvas"><canvas ref={canvasRef} className="qr-canvas-el" /></div>
            <div className="qr-downloads">
              <button className="btn btn-primary btn-sm" onClick={() => downloadRaster("png")}>PNG</button>
              <button className="btn btn-ghost btn-sm" onClick={downloadSVG}>SVG</button>
              <button className="btn btn-ghost btn-sm" onClick={() => downloadRaster("jpeg")}>JPEG</button>
              <button className="btn btn-ghost btn-sm" onClick={printQR}>🖨 {t("Print")}</button>
            </div>
            {lowContrast && <div className="qr-warn">⚠ {t("Low contrast — this may not scan. Use a dark foreground on a light background.")}</div>}
            <div className="qr-tip muted mono" style={{ wordBreak: "break-all" }} dir="ltr">{encoded}</div>
            <div className="qr-tip muted">{t("Tip: always test-scan before printing.")}</div>
          </div>

          <div className="qr-controls">
            <label className="qr-field">
              <span>{t("Dot style")}</span>
              <select value={design.dotStyle} onChange={(e) => set("dotStyle", e.target.value as DotType)}>
                {dotStyles().map((s) => <option key={s.value} value={s.value}>{s.label}</option>)}
              </select>
            </label>
            <label className="qr-field">
              <span>{t("Corners")}</span>
              <select value={design.cornerStyle} onChange={(e) => set("cornerStyle", e.target.value as CornerType)}>
                {cornerStyles().map((s) => <option key={s.value} value={s.value}>{s.label}</option>)}
              </select>
            </label>
            <label className="qr-field">
              <span>{t("Foreground")}</span>
              <input type="color" value={design.fg} onChange={(e) => set("fg", e.target.value)} />
            </label>
            <label className="qr-field">
              <span>{t("Gradient")}</span>
              <input type="checkbox" checked={design.gradient} onChange={(e) => set("gradient", e.target.checked)} />
            </label>
            {design.gradient && (
              <label className="qr-field">
                <span>{t("Gradient end")}</span>
                <input type="color" value={design.fg2} onChange={(e) => set("fg2", e.target.value)} />
              </label>
            )}
            <label className="qr-field">
              <span>{t("Background")}</span>
              <input type="color" value={design.bg} disabled={design.transparent} onChange={(e) => set("bg", e.target.value)} />
            </label>
            <label className="qr-field">
              <span>{t("Transparent")}</span>
              <input type="checkbox" checked={design.transparent} onChange={(e) => set("transparent", e.target.checked)} />
            </label>

            {/* --- branded features (premium) --- */}
            <div className="qr-premium">
              <div className="qr-premium-head">
                {t("Branding")} {!canBrand && <span className="qr-lock">🔒 {t("upgrade to unlock")}</span>}
              </div>
              {!canBrand && <div className="limit-nudge" style={{ margin: "4px 0 8px" }}><UpgradeOrInvite field="customQR" /></div>}
              <label className="qr-field">
                <span>{t("Center logo")}</span>
                <span style={{ display: "flex", gap: 6 }}>
                  <label className={"btn btn-ghost btn-sm" + (canBrand ? "" : " is-disabled")} style={{ cursor: canBrand ? "pointer" : "not-allowed" }}>
                    {design.logo ? t("Replace") : t("Upload")}
                    <input type="file" accept="image/*" hidden disabled={!canBrand} onChange={onLogo} />
                  </label>
                  {design.logo && <button className="btn btn-ghost btn-sm" onClick={() => set("logo", "")}>{t("Remove")}</button>}
                </span>
              </label>
              <label className="qr-field">
                <span>{t("Frame")}</span>
                <input type="checkbox" checked={design.frame} disabled={!canBrand} onChange={(e) => set("frame", e.target.checked)} />
              </label>
              {design.frame && (
                <>
                  <label className="qr-field">
                    <span>{t("Frame color")}</span>
                    <input type="color" value={design.frameColor} onChange={(e) => set("frameColor", e.target.value)} />
                  </label>
                  <label className="qr-field">
                    <span>{t("Caption")}</span>
                    <input className="fld-input" style={{ maxWidth: 150 }} value={design.caption} onChange={(e) => set("caption", e.target.value)} />
                  </label>
                </>
              )}
            </div>

            {error && <div className="err" style={{ marginTop: 4 }}>{error}</div>}
            <button className="btn btn-primary" style={{ marginTop: 6 }} disabled={busy || saved} onClick={() => void save()}>
              {busy ? <span className="spinner" /> : saved ? t("Saved ✓") : code ? t("Save design of “{name}”", { name: code.name || code.ref }) : t("Save design")}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
