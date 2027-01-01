import { useEffect, useRef, useState } from "react";
import worldSvg from "../assets/world.svg?raw";
import { countryName } from "./CountryBreakdown";
import { HeatLegend } from "./svgcharts";
import { heatStep } from "../lib/heatmap";
import { dir, fmtNum, t } from "../lib/i18n";

const SVGNS = "http://www.w3.org/2000/svg";
const ISO2 = /^[A-Z]{2}$/;

/** The countries of byCountry the map can plot (ISO-3166 alpha-2 codes, not UNKNOWN) and their largest count. */
export function plotted(byCountry: Record<string, number> | undefined): { counts: Record<string, number>; max: number } {
  const counts: Record<string, number> = {};
  let max = 0;
  for (const [c, n] of Object.entries(byCountry ?? {})) {
    if (!ISO2.test(c) || !(n > 0)) continue;
    counts[c] = n;
    max = Math.max(max, n);
  }
  return { counts, max };
}

// A dependency-free choropleth: the bundled Natural Earth world SVG (one <path id="XX"> per ISO country) is
// injected once, then each country is tinted on the weekday × hour heatmap's scale (heatStep, the heat-1..5
// classes: the same hue and steps, so the two read alike), with a native tooltip and a readout under the map.
// onPick: clicking a country with clicks filters the page by it (or clears that filter). picked: the
// countries to highlight — those the page is filtered by and those of picked cities — drawn with a thick
// outline (visible in every theme whatever the fill) while the others fade. emptyText: shown over the
// (grey) map when no click has a known country.
export function WorldMap({ byCountry, onPick, picked, emptyText }: {
  byCountry: Record<string, number>;
  onPick?: (code: string) => void;
  picked?: (code: string) => boolean;
  emptyText?: string;
}) {
  const ref = useRef<HTMLDivElement>(null);
  const pickRef = useRef(onPick);
  pickRef.current = onPick;
  const { counts, max } = plotted(byCountry);
  const countsKey = JSON.stringify(counts);
  const [hover, setHover] = useState<string | null>(null);
  const [anyPicked, setAnyPicked] = useState(false);

  useEffect(() => {
    const root = ref.current;
    if (!root) return;
    let some = false;
    root.querySelectorAll<SVGPathElement>("path").forEach((p) => {
      const n = counts[p.id] ?? 0;
      const sel = !!picked?.(p.id);
      some ||= sel;
      for (let k = 1; k <= 5; k++) p.classList.remove(`heat-${k}`);
      const step = heatStep(n, max);
      if (step > 0) p.classList.add(`heat-${step}`);
      p.classList.toggle("picked", sel);
      p.classList.toggle("pickable", !!onPick && (n > 0 || sel));
      let title = p.querySelector<SVGTitleElement>("title");
      if (!title) {
        title = document.createElementNS(SVGNS, "title") as SVGTitleElement;
        p.appendChild(title);
      }
      title.textContent = n > 0 ? `${countryName(p.id)}: ${fmtNum(n)} ${t("clicks")}` : countryName(p.id);
    });
    // a picked country is drawn last so its outline isn't hidden under its neighbours'
    root.querySelectorAll<SVGPathElement>("path.picked").forEach((p) => p.parentNode?.appendChild(p));
    setAnyPicked(some);
    // counts by value (countsKey)
  }, [countsKey, max, picked, onPick]);

  // one listener for the whole map: the country under the pointer, if it can be picked
  function click(e: React.MouseEvent<HTMLDivElement>) {
    const path = (e.target as Element).closest?.("path");
    if (path?.id && path.classList.contains("pickable")) pickRef.current?.(path.id);
  }
  function over(e: React.PointerEvent<HTMLDivElement>) {
    const path = (e.target as Element).closest?.("path");
    setHover(path?.id || null);
  }

  const empty = max === 0;
  const hn = hover ? counts[hover] ?? 0 : 0;
  return (
    <div className="card pad">
      <div className="chart-head">
        <h2>{t("Clicks by country")}</h2>
        <span className="muted">{onPick && !empty ? t("click a country to filter") : ""}</span>
        {!empty && <span style={{ marginInlineStart: "auto" }}><HeatLegend /></span>}
      </div>
      {empty && <div className="muted" style={{ fontSize: 12.5, marginBottom: 6 }}>{emptyText ?? t("No clicks in this period")}</div>}
      {/* the country list next to it is the keyboard-accessible way to pick; the map adds the pointer */}
      <div className={"worldmap" + (anyPicked ? " has-picked" : "")} ref={ref} onClick={click} onPointerOver={over}
        onPointerLeave={() => setHover(null)} dangerouslySetInnerHTML={{ __html: worldSvg }} />
      {!empty && (
        <div className="heat-readout" dir={dir()} aria-live="polite">
          {hover ? (
            <>
              <span className={`heat-cell heat-${heatStep(hn, max)}`} />
              <span>{countryName(hover)}</span>
              <span className="tnum">{fmtNum(hn)} {t("clicks")}</span>
            </>
          ) : (
            <span className="muted">{t("Point at a country to see its clicks")}</span>
          )}
        </div>
      )}
    </div>
  );
}
