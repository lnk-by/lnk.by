import { useEffect, useRef, useState, type ChangeEvent } from "react";
import QRCodeStyling from "qr-code-styling";
import { api } from "../api/client";
import { useEscape } from "../lib/useEscape";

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

const DEFAULT: QRDesign = {
  dotStyle: "rounded",
  cornerStyle: "extra-rounded",
  fg: "#000000",
  fg2: "#333333",
  gradient: false,
  bg: "#ffffff",
  transparent: false,
  logo: "",
  frame: false,
  caption: "Scan me",
  frameColor: "#000000",
};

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

const DOT_STYLES: DotType[] = ["square", "rounded", "dots", "classy", "extra-rounded"];
const CORNER_STYLES: CornerType[] = ["square", "extra-rounded", "dot"];

export function QRPanel({ url, shortKey, canBrand, onClose }: { url: string; shortKey: string; canBrand: boolean; onClose: () => void }) {
  useEscape(onClose);
  const [design, setDesign] = useState<QRDesign>(DEFAULT);
  const [saved, setSaved] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const qrRef = useRef<QRCodeStyling | null>(null);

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

  useEffect(() => {
    qrRef.current = new QRCodeStyling(qrOptions(url, DEFAULT));
  }, [url]);

  // re-render the QR and composite it (with frame/caption) into the preview canvas
  useEffect(() => {
    let cancelled = false;
    setSaved(false);
    const qr = qrRef.current;
    if (!qr) return;
    qr.update(qrOptions(url, design));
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

  function downloadRaster(ext: "png" | "jpeg") {
    const canvas = canvasRef.current;
    if (!canvas) return;
    if (ext === "jpeg") {
      // JPEG has no transparency — flatten on white first
      const t = document.createElement("canvas");
      t.width = canvas.width;
      t.height = canvas.height;
      const tc = t.getContext("2d");
      if (tc) {
        tc.fillStyle = "#ffffff";
        tc.fillRect(0, 0, t.width, t.height);
        tc.drawImage(canvas, 0, 0);
      }
      t.toBlob((b) => saveBlob(b, `qr-${shortKey}.jpg`), "image/jpeg", 0.92);
    } else {
      canvas.toBlob((b) => saveBlob(b, `qr-${shortKey}.png`), "image/png");
    }
  }

  function downloadSVG() {
    // unframed → native vector SVG; framed → the composite embedded in an SVG
    if (!design.frame) {
      void qrRef.current?.download({ name: `qr-${shortKey}`, extension: "svg" });
      return;
    }
    const canvas = canvasRef.current;
    if (!canvas) return;
    const data = canvas.toDataURL("image/png");
    const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="${canvas.width}" height="${canvas.height}" viewBox="0 0 ${canvas.width} ${canvas.height}"><image href="${data}" width="${canvas.width}" height="${canvas.height}"/></svg>`;
    saveBlob(new Blob([svg], { type: "image/svg+xml" }), `qr-${shortKey}.svg`);
  }

  function printQR() {
    const canvas = canvasRef.current;
    if (!canvas) return;
    const data = canvas.toDataURL("image/png");
    const w = window.open("", "_blank");
    if (!w) return;
    w.document.write(
      `<!doctype html><title>QR</title><style>body{margin:0;height:100vh;display:flex;flex-direction:column;align-items:center;justify-content:center;font-family:system-ui,sans-serif}img{width:340px;max-width:70vw}p{margin-top:18px;color:#555;font-size:14px}</style>` +
        `<img src="${data}"><p>${url}</p><script>onload=function(){print()}<\/script>`,
    );
    w.document.close();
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
            <div className="qr-canvas"><canvas ref={canvasRef} className="qr-canvas-el" /></div>
            <div className="qr-downloads">
              <button className="btn btn-primary btn-sm" onClick={() => downloadRaster("png")}>PNG</button>
              <button className="btn btn-ghost btn-sm" onClick={downloadSVG}>SVG</button>
              <button className="btn btn-ghost btn-sm" onClick={() => downloadRaster("jpeg")}>JPEG</button>
              <button className="btn btn-ghost btn-sm" onClick={printQR}>🖨 Print</button>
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

            {/* --- branded features (premium) --- */}
            <div className="qr-premium">
              <div className="qr-premium-head">
                Branding {!canBrand && <span className="qr-lock">🔒 upgrade to unlock</span>}
              </div>
              <label className="qr-field">
                <span>Center logo</span>
                <span style={{ display: "flex", gap: 6 }}>
                  <label className={"btn btn-ghost btn-sm" + (canBrand ? "" : " is-disabled")} style={{ cursor: canBrand ? "pointer" : "not-allowed" }}>
                    {design.logo ? "Replace" : "Upload"}
                    <input type="file" accept="image/*" hidden disabled={!canBrand} onChange={onLogo} />
                  </label>
                  {design.logo && <button className="btn btn-ghost btn-sm" onClick={() => set("logo", "")}>Remove</button>}
                </span>
              </label>
              <label className="qr-field">
                <span>Frame</span>
                <input type="checkbox" checked={design.frame} disabled={!canBrand} onChange={(e) => set("frame", e.target.checked)} />
              </label>
              {design.frame && (
                <>
                  <label className="qr-field">
                    <span>Frame color</span>
                    <input type="color" value={design.frameColor} onChange={(e) => set("frameColor", e.target.value)} />
                  </label>
                  <label className="qr-field">
                    <span>Caption</span>
                    <input className="fld-input" style={{ maxWidth: 150 }} value={design.caption} onChange={(e) => set("caption", e.target.value)} />
                  </label>
                </>
              )}
            </div>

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
