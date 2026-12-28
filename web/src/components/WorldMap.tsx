import { useEffect, useRef } from "react";
import worldSvg from "../assets/world.svg?raw";
import { countryName } from "./CountryBreakdown";
import { fmtNum, t } from "../lib/i18n";

const SVGNS = "http://www.w3.org/2000/svg";

// A dependency-free choropleth: the bundled Natural Earth world SVG (one <path id="XX"> per
// ISO country) is injected once, then each country is tinted by click intensity and given a
// native hover tooltip. Darker = more clicks.
// onPick: clicking a country with clicks filters the page by it (or clears that filter); picked: the
// countries the page is filtered by, drawn in coral with an outline (the country list marks the same rows).
export function WorldMap({ byCountry, onPick, picked }: { byCountry: Record<string, number>; onPick?: (code: string) => void; picked?: (code: string) => boolean }) {
  const ref = useRef<HTMLDivElement>(null);
  const pickRef = useRef(onPick);
  pickRef.current = onPick;
  const max = Math.max(1, ...Object.values(byCountry));
  const total = Object.values(byCountry).reduce((a, b) => a + b, 0);

  useEffect(() => {
    const root = ref.current;
    if (!root) return;
    root.querySelectorAll<SVGPathElement>("path").forEach((p) => {
      const n = byCountry[p.id] ?? 0;
      const sel = !!picked?.(p.id);
      // sqrt scale so low-traffic countries stay visible; untouched countries keep the base fill
      p.style.fill = sel
        ? "var(--coral)"
        : n > 0
          ? `color-mix(in srgb, var(--primary) ${Math.round((0.18 + 0.82 * Math.sqrt(n / max)) * 100)}%, var(--line-2))`
          : "";
      p.classList.toggle("picked", sel);
      p.classList.toggle("pickable", !!onPick && (n > 0 || sel));
      let title = p.querySelector<SVGTitleElement>("title");
      if (!title) {
        title = document.createElementNS(SVGNS, "title") as SVGTitleElement;
        p.appendChild(title);
      }
      title.textContent = n > 0 ? `${countryName(p.id)}: ${fmtNum(n)}` : countryName(p.id);
    });
    // a picked country is drawn last so its outline isn't hidden under its neighbours'
    root.querySelectorAll<SVGPathElement>("path.picked").forEach((p) => p.parentNode?.appendChild(p));
  }, [byCountry, max, picked, onPick]);

  // one listener for the whole map: the country under the pointer, if it can be picked
  function click(e: React.MouseEvent<HTMLDivElement>) {
    const path = (e.target as Element).closest?.("path");
    if (path?.id && path.classList.contains("pickable")) pickRef.current?.(path.id);
  }

  if (total === 0) return null; // nothing to plot

  return (
    <div className="card pad">
      <div className="chart-head"><h2>{t("Clicks by country")}</h2><span className="muted">{onPick ? t("darker = more clicks · click a country to filter") : t("darker = more clicks")}</span></div>
      {/* the country list next to it is the keyboard-accessible way to pick; the map adds the pointer */}
      <div className="worldmap" ref={ref} onClick={click} dangerouslySetInnerHTML={{ __html: worldSvg }} />
    </div>
  );
}
