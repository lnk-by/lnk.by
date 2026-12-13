import { useEffect, useRef, useState, type ChangeEvent } from "react";
import QRCodeStyling from "qr-code-styling";
import { api } from "../api/client";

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
}

const DEFAULT: QRDesign = {
  dotStyle: "rounded",
  cornerStyle: "extra-rounded",
  fg: "#1b35e0",
  fg2: "#6e8bff",
  gradient: false,
  bg: "#ffffff",
  transparent: false,
  logo: "",
};

const RENDER = 1000; // render large so downloads are crisp; CSS scales the on-screen preview

function options(url: string, d: QRDesign) {
  const dots = d.gradient
    ? { type: d.dotStyle, gradient: { type: "linear" as const, rotation: 0.78, colorStops: [{ offset: 0, color: d.fg }, { offset: 1, color: d.fg2 }] } }
    : { type: d.dotStyle, color: d.fg };
  return {
    width: RENDER,
    height: RENDER,
    data: url,
    margin: 40, // quiet zone — required for scanning
    qrOptions: { errorCorrectionLevel: (d.logo ? "H" : "Q") as "H" | "Q" }, // bump to H when a logo covers dots
    dotsOptions: dots,
    backgroundOptions: { color: d.transparent ? "transparent" : d.bg },
    cornersSquareOptions: { type: d.cornerStyle, color: d.fg },
    cornersDotOptions: { color: d.fg },
    image: d.logo || undefined,
    imageOptions: { margin: 16, imageSize: 0.22, crossOrigin: "anonymous" }, // cap logo so it stays scannable
  };
}

// --- contrast guardrail: a QR needs strong foreground/background contrast to scan reliably ---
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
  const l1 = lum(a);
  const l2 = lum(b);
  return (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
}

const DOT_STYLES: DotType[] = ["square", "rounded", "dots", "classy", "extra-rounded"];
const CORNER_STYLES: CornerType[] = ["square", "rounded", "dot"].map((s) => (s === "rounded" ? "extra-rounded" : s)) as CornerType[];

export function QRPanel({ url, shortKey, onClose }: { url: string; shortKey: string; onClose: () => void }) {
  const [design, setDesign] = useState<QRDesign>(DEFAULT);
  const [saved, setSaved] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const previewRef = useRef<HTMLDivElement>(null);
  const qrRef = useRef<QRCodeStyling | null>(null);

  // load a saved design (if any)
  useEffect(() => {
    let alive = true;
    api
      .getQR(shortKey)
      .then((cfg) => {
        if (alive && cfg && Object.keys(cfg).length) setDesign({ ...DEFAULT, ...(cfg as Partial<QRDesign>) });
      })
      .catch(() => {});
    return () => { alive = false; };
  }, [shortKey]);

  // create + mount the QR once
  useEffect(() => {
    const qr = new QRCodeStyling(options(url, DEFAULT));
    qrRef.current = qr;
    if (previewRef.current) {
      previewRef.current.innerHTML = "";
      qr.append(previewRef.current);
    }
  }, [url]);

  // re-render on any change
  useEffect(() => {
    qrRef.current?.update(options(url, design));
    setSaved(false);
  }, [url, design]);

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

  function download(extension: "png" | "svg" | "jpeg") {
    void qrRef.current?.download({ name: `qr-${shortKey}`, extension });
  }

  async function save() {
    setBusy(true);
    setError(null);
    try {
      await api.saveQR(shortKey, design);
      setSaved(true);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Couldn't save the design.");
    } finally {
      setBusy(false);
    }
  }

  const lowContrast = !design.transparent && contrast(design.fg, design.bg) < 2.2;

  return (
    <div className="modal-overlay" onClick={onClose}>
      <div className="modal qr-modal" onClick={(e) => e.stopPropagation()}>
        <div className="modal-head">
          <h2 style={{ fontSize: 16 }}>QR code</h2>
          <button className="iconbtn" onClick={onClose} aria-label="Close">✕</button>
        </div>

        <div className="qr-body">
          <div className="qr-preview">
            <div ref={previewRef} className="qr-canvas" />
            <div className="qr-downloads">
              <button className="btn btn-primary btn-sm" onClick={() => download("png")}>PNG</button>
              <button className="btn btn-ghost btn-sm" onClick={() => download("svg")}>SVG</button>
              <button className="btn btn-ghost btn-sm" onClick={() => download("jpeg")}>JPEG</button>
            </div>
            {lowContrast && <div className="qr-warn">⚠ Low contrast — this may not scan. Use a dark foreground on a light background.</div>}
            <div className="qr-tip muted">Tip: always test-scan before printing.</div>
          </div>

          <div className="qr-controls">
            <label className="qr-field">
              <span>Dot style</span>
              <select value={design.dotStyle} onChange={(e) => set("dotStyle", e.target.value as DotType)}>
                {DOT_STYLES.map((s) => <option key={s} value={s}>{s}</option>)}
              </select>
            </label>
            <label className="qr-field">
              <span>Corners</span>
              <select value={design.cornerStyle} onChange={(e) => set("cornerStyle", e.target.value as CornerType)}>
                {CORNER_STYLES.map((s) => <option key={s} value={s}>{s}</option>)}
              </select>
            </label>

            <label className="qr-field">
              <span>Foreground</span>
              <input type="color" value={design.fg} onChange={(e) => set("fg", e.target.value)} />
            </label>
            <label className="qr-field">
              <span>Gradient</span>
              <input type="checkbox" checked={design.gradient} onChange={(e) => set("gradient", e.target.checked)} />
            </label>
            {design.gradient && (
              <label className="qr-field">
                <span>Gradient end</span>
                <input type="color" value={design.fg2} onChange={(e) => set("fg2", e.target.value)} />
              </label>
            )}

            <label className="qr-field">
              <span>Background</span>
              <input type="color" value={design.bg} disabled={design.transparent} onChange={(e) => set("bg", e.target.value)} />
            </label>
            <label className="qr-field">
              <span>Transparent</span>
              <input type="checkbox" checked={design.transparent} onChange={(e) => set("transparent", e.target.checked)} />
            </label>

            <label className="qr-field">
              <span>Center logo</span>
              <span style={{ display: "flex", gap: 6 }}>
                <label className="btn btn-ghost btn-sm" style={{ cursor: "pointer" }}>
                  {design.logo ? "Replace" : "Upload"}
                  <input type="file" accept="image/*" hidden onChange={onLogo} />
                </label>
                {design.logo && <button className="btn btn-ghost btn-sm" onClick={() => set("logo", "")}>Remove</button>}
              </span>
            </label>

            {error && <div className="err" style={{ marginTop: 4 }}>{error}</div>}
            <button className="btn btn-primary" style={{ marginTop: 6 }} disabled={busy || saved} onClick={() => void save()}>
              {busy ? <span className="spinner" /> : saved ? "Saved ✓" : "Save design"}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
