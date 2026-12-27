import { t } from "./i18n";

// Visitor counting periods (docs/CLICK_EVENTS.md, "Visitors"), shortest first.
export type VisitorPeriod = "day" | "week" | "month" | "quarter" | "year";
export const VISITOR_PERIODS: VisitorPeriod[] = ["day", "week", "month", "quarter", "year"];

// The plan cap (maxVisitorPeriodDays) each period needs.
export const VISITOR_PERIOD_DAYS: Record<VisitorPeriod, number> = { day: 1, week: 7, month: 31, quarter: 92, year: 366 };

// "A day", "A week", … (a function: labels follow the UI language).
export function visitorPeriodLabel(p: VisitorPeriod): string {
  switch (p) {
    case "day": return t("A day");
    case "week": return t("A week");
    case "month": return t("A month");
    case "quarter": return t("3 months");
    case "year": return t("A year");
  }
  return p;
}

// "per day", "per week", … for the note under the visitor counts.
export function perVisitorPeriod(p: VisitorPeriod): string {
  switch (p) {
    case "day": return t("per day");
    case "week": return t("per week");
    case "month": return t("per month");
    case "quarter": return t("per 3 months");
    case "year": return t("per year");
  }
  return p;
}
