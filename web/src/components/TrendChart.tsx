import { useMemo, useState } from "react";
import { SeriesChart, type Series } from "./svgcharts";
import { RangePicker, type Preset } from "./RangePicker";
import { addDays, todayIn } from "../lib/period";
import { fraudPoints, OTHER, type FraudDay } from "../lib/fraudTrend";
import { fmtNum, t } from "../lib/i18n";

// Daily flagged URL-creation attempts (docs/FRAUD_EVENTS.md), one line per detector, with the same
// RangePicker presets as before. Days are the viewer's (`tz`, the zone the data was requested in). Counts
// every flagged attempt, including anonymous "quick shorten" — the one place anonymous abuse is visible.
// Expects up to ~a year of data; the selected window is zero-filled.
export function TrendChart({ data, tz }: { data: FraudDay[]; tz: string }) {
  const today = todayIn(tz);
  const [from, setFrom] = useState(() => addDays(today, -29));
  const [to, setTo] = useState(today);

  const presets: Preset[] = [
    { label: t("7d"), from: addDays(today, -6), to: today },
    { label: t("30d"), from: addDays(today, -29), to: today },
    { label: t("90d"), from: addDays(today, -89), to: today },
  ];

  const points = useMemo(() => fraudPoints(data, from, to), [data, from, to]);
  const series: Series[] = points.series.map((s) => ({ id: s.detector || "-", label: detectorLabel(s.detector), slot: s.slot, values: s.values }));

  return (
    <div className="card pad">
      <div className="chart-head">
        <h2 style={{ fontSize: 15 }}>{t("Flagged URL attempts")}</h2>
        <span className="muted" style={{ fontSize: 12.5 }}>{fmtNum(points.total)} · <span dir="ltr">{from} → {to}</span></span>
      </div>
      <RangePicker from={from} to={to} setFrom={setFrom} setTo={setTo} presets={presets} max={today} />
      <SeriesChart labels={points.labels} ticks={points.ticks} series={series} unit={t("attempts")}
        emptyText={t("No flagged attempts recorded yet.")} />
    </div>
  );
}

/** What found it, for the legend: a detector of the URL screening, or a brand-reserved short code. */
function detectorLabel(detector: string): string {
  switch (detector) {
    case "heuristic":
      return t("Lookalike check");
    case "webrisk":
      return t("Google Web Risk");
    case "parse":
      return t("Invalid URL");
    case "scheme":
      return t("Script or file link");
    case "reservation":
      return t("Reserved short code");
    case "":
      return t("Not recorded (earlier)");
    case OTHER:
      return t("Other");
    default:
      return detector;
  }
}
