import { useEffect, useRef } from "react";
import worldSvg from "../assets/world.svg?raw";
import { countryName } from "./CountryBreakdown";
import { fmtNum, t } from "../lib/i18n";

const SVGNS = "http://www.w3.org/2000/svg";

// A dependency-free choropleth: the bundled Natural Earth world SVG (one <path id="XX"> per
// ISO country) is injected once, then each country is tinted by click intensity and given a
// native hover tooltip. Darker = more clicks.
export function WorldMap({ byCountry }: { byCountry: Record<string, number> }) {
  const ref = useRef<HTMLDivElement>(null);
  const max = Math.max(1, ...Object.values(byCountry));
  const total = Object.values(byCountry).reduce((a, b) => a + b, 0);

  useEffect(() => {
    const root = ref.current;
    if (!root) return;
    root.querySelectorAll<SVGPathElement>("path").forEach((p) => {
      const n = byCountry[p.id] ?? 0;
      // sqrt scale so low-traffic countries stay visible; untouched countries keep the base fill
      p.style.fill = n > 0
        ? `color-mix(in srgb, var(--primary) ${Math.round((0.18 + 0.82 * Math.sqrt(n / max)) * 100)}%, var(--line-2))`
        : "";
      let title = p.querySelector<SVGTitleElement>("title");
      if (!title) {
        title = document.createElementNS(SVGNS, "title") as SVGTitleElement;
        p.appendChild(title);
      }
      title.textContent = n > 0 ? `${countryName(p.id)}: ${fmtNum(n)}` : countryName(p.id);
    });
  }, [byCountry, max]);

  if (total === 0) return null; // nothing to plot

  return (
    <div className="card pad">
      <div className="chart-head"><h2>{t("Clicks by country")}</h2><span className="muted">{t("darker = more clicks")}</span></div>
      <div className="worldmap" ref={ref} dangerouslySetInnerHTML={{ __html: worldSvg }} />
    </div>
  );
}
