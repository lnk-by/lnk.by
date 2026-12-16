import { useRef, useState } from "react";
import type { CSSProperties } from "react";
import { createPortal } from "react-dom";

const ZOOM_W = 360;
const ZOOM_H = 300; // upper bound (image + caption) used only to keep the popover on-screen

// ThumbHover shows a small preview thumbnail that, on hover, enlarges into a floating card rendered in
// a portal with fixed positioning — so it escapes the Links table's overflow:auto/hidden clipping. The
// popover is pointer-transparent, so moving onto it never causes flicker.
export function ThumbHover({ src, title, description }: { src: string; title?: string; description?: string }) {
  const ref = useRef<HTMLImageElement>(null);
  const [rect, setRect] = useState<DOMRect | null>(null);

  const show = () => ref.current && setRect(ref.current.getBoundingClientRect());
  const hide = () => setRect(null);

  let style: CSSProperties | undefined;
  if (rect) {
    const gap = 10;
    const openRight = rect.right + gap + ZOOM_W <= window.innerWidth;
    const left = openRight ? rect.right + gap : Math.max(8, rect.left - gap - ZOOM_W);
    const top = Math.max(8, Math.min(rect.top + rect.height / 2 - ZOOM_H / 2, window.innerHeight - ZOOM_H - 8));
    style = { left, top, width: ZOOM_W };
  }

  return (
    <>
      <img ref={ref} className="lk-thumb" src={src} alt="" loading="lazy" onMouseEnter={show} onMouseLeave={hide} />
      {rect &&
        createPortal(
          <div className="lk-thumb-zoom" style={style}>
            <img src={src} alt="" />
            {(title || description) && (
              <div className="lk-thumb-zoom-cap">
                {title && <div className="lk-thumb-zoom-title">{title}</div>}
                {description && <div className="lk-thumb-zoom-desc">{description}</div>}
              </div>
            )}
          </div>,
          document.body,
        )}
    </>
  );
}
