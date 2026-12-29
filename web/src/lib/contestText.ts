// Display text for referral contests (docs/REFERRAL_CONTESTS.md): the own-rank line, prizes, public names
// and the rules page, all built from the server's data and config. Functions, not constants: the text is
// translated in the current UI language.
import type { ContestConfig, ContestPeriod, ContestPeriodStanding, ContestPrize, ContestPublicEntry, ContestRules } from "../api/types";
import { countryName } from "./countries";
import { fmtDate, fmtNum, t } from "./i18n";

/** The contest icon (🏆), one look everywhere contests show; the bonus itself keeps 🎁. */
export const CONTEST_ICON = "🏆";

/** "2×", "1.5×". */
export const fmtMultiplier = (m: number): string => fmtNum(m, { maximumFractionDigits: 2 }) + "×";

/** "December 2026" for a month, "2026" for a year (UTC calendar, like the contests). */
export function periodLabel(period: ContestPeriod, startsAt: string): string {
  if (period === "year") return String(new Date(startsAt).getUTCFullYear());
  return fmtDate(startsAt, { month: "long", year: "numeric", timeZone: "UTC" });
}

/** A public entry's name: the consented name, else "an organization from Israel" (or "an organization"). */
export function publicEntryName(e: Pick<ContestPublicEntry, "name" | "country">): string {
  if (e.name) return e.name;
  return e.country ? t("an organization from {country}", { country: countryName(e.country) }) : t("an organization");
}

/** Whole days left until the period ends (0 on the last day). */
export function daysLeft(endsAt: string, now: number = Date.now()): number {
  return Math.max(0, Math.floor((new Date(endsAt).getTime() - now) / 86_400_000));
}

/**
 * The own-rank line: "You're #3 this month (5 paying friends) · #1 in Israel · 4 more to reach #2".
 * Without confirmed friends yet: "No paying friends confirmed this month yet · 3 more to qualify".
 */
export function rankLine(ps: ContestPeriodStanding): string {
  const parts: string[] = [];
  const main = ps.overall ?? ps.country;
  const year = ps.period === "year";
  if (!main || main.rank === 0) {
    parts.push(year ? t("No paying friends confirmed this year yet") : t("No paying friends confirmed this month yet"));
  } else if (ps.overall) {
    parts.push(year
      ? t("You're #{rank} this year ({count} paying friends)", { rank: ps.overall.rank, count: ps.overall.qualified })
      : t("You're #{rank} this month ({count} paying friends)", { rank: ps.overall.rank, count: ps.overall.qualified }));
  }
  if (ps.country && ps.country.rank > 0 && ps.country.country) {
    const where = t("#{rank} in {country}", { rank: ps.country.rank, country: countryName(ps.country.country) });
    if (!ps.overall) {
      parts.push(year
        ? t("You're {where} this year ({count} paying friends)", { where, count: ps.country.qualified })
        : t("You're {where} this month ({count} paying friends)", { where, count: ps.country.qualified }));
    } else {
      parts.push(where);
    }
  }
  const gap = main?.gap;
  if (gap && gap.toQualify > 0) {
    parts.push(t("{count} more to qualify", { count: gap.toQualify }));
  } else if (gap && main && main.rank > 0 && gap.toNext > 0) {
    parts.push(t("{count} more to reach #{rank}", { count: gap.toNext, rank: gap.nextRank }));
  }
  return parts.join(" · ");
}

/** Where a prize was won: "overall" or "in Israel". */
const prizeWhere = (p: Pick<ContestPrize, "scope" | "country">): string =>
  p.scope === "country" && p.country ? t("in {country}", { country: countryName(p.country) }) : t("overall");

/** The last day a prize counts (its end is exclusive). */
const lastDay = (until: string): string => fmtDate(new Date(new Date(until).getTime() - 86_400_000), { timeZone: "UTC" });

/** One prize in a line: "You won December 2026 overall (#1): 2× your Referral bonus until 31 January 2027". */
export function prizeLine(p: ContestPrize): string {
  const vars = { period: periodLabel(p.period, p.startsAt), where: prizeWhere(p), rank: p.rank, multiplier: fmtMultiplier(p.multiplier) };
  switch (p.status) {
    case "active":
      return t("You won {period} {where} (#{rank}): {multiplier} your Referral bonus until {date}", { ...vars, date: p.until ? lastDay(p.until) : "—" });
    case "pending":
      return t("You won {period} {where} (#{rank}): {multiplier} your Referral bonus, starting after review", vars);
    case "ended":
      return t("{period} {where} (#{rank}): {multiplier}, ended", vars);
    case "revoked":
    case "rejected":
      return t("{period} {where} (#{rank}): the prize was withdrawn", vars);
    default:
      return "";
  }
}

/** "#1 — 2×, #2 — 1.5×" for a period's places. */
export function placesText(multipliers: number[], winners: number): string {
  const out: string[] = [];
  for (let i = 0; i < winners && multipliers.length > 0; i++) {
    out.push(t("#{rank} — {multiplier}", { rank: i + 1, multiplier: fmtMultiplier(multipliers[Math.min(i, multipliers.length - 1)]) }));
  }
  return out.join(", ");
}

/** The rules page, as paragraphs, generated from the config (docs/REFERRAL_CONTESTS.md, "Rules / terms page"). */
export function rulesSentences(r: ContestRules): string[] {
  const out: string[] = [];
  if (r.startsAt) out.push(t("The first contest starts on {date}.", { date: fmtDate(r.startsAt, { timeZone: "UTC" }) }));
  out.push(t("Who takes part: every organization that earns a Referral bonus. Our own team's organizations and organizations with a referral removed for abuse in the last 12 months don't take part."));
  out.push(t("What counts: friends who became confirmed paying users — their first payment stood for {count} days (a payment refunded in that time doesn't count). A friend counts in the month their first {count} paid days complete.", { count: r.holdDays }));
  for (const p of r.periods) {
    const contest = p.period === "year" ? t("Yearly contest (calendar year)") : t("Monthly contest (calendar month)");
    out.push(t("{contest}: the top {count} organizations with at least {min} paying friends win {prizes}.", {
      contest, count: p.winners, min: p.minQualified, prizes: placesText(p.multipliers, p.winners),
    }));
  }
  const country = r.scopes.includes("country");
  const overall = r.scopes.includes("overall");
  if (overall && country) {
    out.push(t("Organizations compete overall and in their country — the organization's country setting as of its first confirmed friend in the period. Organizations without a country compete overall only."));
  } else if (country) {
    out.push(t("Organizations compete in their country — the organization's country setting as of its first confirmed friend in the period."));
  } else {
    out.push(t("Organizations compete overall."));
  }
  out.push(t("Ties: more paying friends first; then the higher total those friends pay; then whoever reached the count first. Entries still tied share the place and the prize."));
  out.push(t("The prize multiplies the part of your Referral bonus that comes from your friends' payments (not milestones, per-friends steps or the step bonus) until the end of the next period: a monthly prize lasts the next month, a yearly prize the next year. The Referral bonus ceilings still apply."));
  out.push(t("Overall and country prizes don't add up — the higher one applies. A monthly and a yearly prize multiply each other, up to {max} in total.", { max: fmtMultiplier(r.maxMultiplier) }));
  out.push(r.autoApprove
    ? t("Results are final on the 1st after the period ends.")
    : t("Results are final on the 1st after the period ends; our team reviews them before the prizes start."));
  out.push(r.reawardOnRevocation
    ? t("A friend removed within {count} days after the results (refund, chargeback, abuse) is taken out of them, and the prize may move to the next organization.", { count: r.revocationDays })
    : t("A friend removed within {count} days after the results (refund, chargeback, abuse) is taken out of them; a winner who no longer wins loses the prize, and the place stays vacant.", { count: r.revocationDays }));
  if (r.excludedCountries.length > 0) {
    out.push(t("Organizations from these countries don't take part: {countries}.", { countries: r.excludedCountries.map(countryName).join(", ") }));
  }
  out.push(t("Winners are named publicly only with their consent — by a person's name, the organization's name, a nickname, or anonymously (\"an organization from Israel\"). Never emails or amounts."));
  out.push(t("Prizes are extra service capacity with no cash value; they can't be exchanged or transferred. Taking part needs no purchase from you."));
  out.push(t("We may change or end contests; prizes already won are honoured."));
  return out;
}

/** The server's default contest rules (referral.DefaultContestConfig), switched off. */
export function defaultContests(): ContestConfig {
  return {
    enabled: false,
    periods: { month: { winners: 1, multipliers: [2], minQualified: 3 }, year: { winners: 1, multipliers: [4], minQualified: 10 } },
    scopes: ["overall", "country"],
    maxMultiplier: 8,
    autoApprove: false,
    excludedCountries: [],
    reawardOnRevocation: true,
  };
}

/** How long after the close a revocation still re-ranks a contest (the server's revocationWindow). */
export const REVOCATION_DAYS = 60;

/** The public rules as the editor's (unsaved) config would publish them — the rules-page preview. */
export function rulesFromConfig(c: ContestConfig, holdDays: number): ContestRules {
  const periods = (["month", "year"] as ContestPeriod[])
    .filter((p) => c.periods[p].winners > 0 && c.periods[p].multipliers.length > 0)
    .map((p) => ({ period: p, winners: c.periods[p].winners, multipliers: c.periods[p].multipliers.slice(0, c.periods[p].winners), minQualified: Math.max(1, c.periods[p].minQualified) }));
  return {
    enabled: c.enabled, periods, scopes: c.scopes, maxMultiplier: c.maxMultiplier, excludedCountries: c.excludedCountries, holdDays,
    autoApprove: c.autoApprove, revocationDays: REVOCATION_DAYS, reawardOnRevocation: c.reawardOnRevocation !== false, startsAt: null,
  };
}

/** Whether two contest configs publish different rules (periods, prizes, minimums, scopes, exclusions, review,
 * re-award) — the editor reminds the superadmin to have a change reviewed while contests are on. */
export function rulesChanged(a: ContestConfig | undefined, b: ContestConfig | undefined): boolean {
  const key = (c: ContestConfig | undefined) => {
    const x = c ?? defaultContests();
    return JSON.stringify([x.periods.month, x.periods.year, [...x.scopes].sort(), x.maxMultiplier, [...x.excludedCountries].sort(), x.autoApprove, x.reawardOnRevocation !== false]);
  };
  return key(a) !== key(b);
}

/** "2, 1.5, 1.25" ⇄ [2, 1.5, 1.25] for the editor; anything that isn't a number is dropped. */
export const multipliersText = (ms: number[]): string => ms.join(", ");
export const parseMultipliers = (s: string): number[] =>
  s.split(/[,;\s]+/).map((x) => Number(x.replace("×", ""))).filter((n) => Number.isFinite(n) && n > 0);
/** "IT, FR" ⇄ ["IT", "FR"]. */
export const parseCountries = (s: string): string[] =>
  [...new Set(s.split(/[,;\s]+/).map((x) => x.trim().toUpperCase()).filter((x) => /^[A-Z]{2}$/.test(x)))];
