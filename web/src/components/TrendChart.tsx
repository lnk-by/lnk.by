import { useState } from "react";
import { BarChart } from "./charts";
import { RangePicker, todayUTC, daysAgoUTC, type Preset } from "./RangePicker";
import { dailyRange } from "../lib/statsview";
import { fmtNum, t } from "../lib/i18n";

// Daily flagged-URL attempts, rendered with the same BarChart + RangePicker as "Clicks per day" (so
// it gets identical dated x-axis ticks, 7d/30d/90d presets, and a custom from/to range) but in a red
// "danger" tone. Counts every flagged attempt, including anonymous "quick shorten" — the one place
// anonymous abuse is visible. Expects up to ~a year of data (oldest-first); dailyRange zero-fills the
// selected window.
export function TrendChart({ data }: { data: { date: string; count: number }[] }) {
  const today = todayUTC();
  const [from, setFrom] = useState(() => daysAgoUTC(29));
  const [to, setTo] = useState(today);

  const presets: Preset[] = [
    { label: t("7d"), from: daysAgoUTC(6), to: today },
    { label: t("30d"), from: daysAgoUTC(29), to: today },
    { label: t("90d"), from: daysAgoUTC(89), to: today },
  ];

  const byDay = Object.fromEntries(data.map((d) => [d.date, d.count]));
  const datums = dailyRange(byDay, from, to);
  const total = datums.reduce((s, d) => s + d.value, 0);

  return (
    <div className="card pad">
      <div className="chart-head">
        <h2 style={{ fontSize: 15 }}>{t("Flagged URL attempts")}</h2>
        <span className="muted" style={{ fontSize: 12.5 }}>{fmtNum(total)} · <span dir="ltr">{from} → {to}</span></span>
      </div>
      <RangePicker from={from} to={to} setFrom={setFrom} setTo={setTo} presets={presets} />
      <BarChart data={datums} tone="danger" emptyText={t("No flagged attempts recorded yet.")} />
    </div>
  );
}
