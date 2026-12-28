// Random traffic split for auto routers (docs/FLOWS.md). The server gives every visit one random number
// rnd in [0, 1) per router — the same for all of the router's rules, and sticky per visitor. So a split is
// written cumulatively: A 30%, B 30% → A `rnd < 0.3`, B `rnd < 0.6`; the first rule that matches wins, so
// A gets 30%, B the next 30%, and the remaining 40% go on to the next rules / the fallback.
//
// Rules with different other conditions (e.g. a split only for country IL) split separately: the shares
// add up within a group of rules sharing the same other conditions.

export interface SplitRow {
  split: number | null; // percent, null = not part of a split
  group: string; // the rule's other conditions; rows of one group split together
}

// rndBelow renders the CEL test for a cumulative share in percent.
function rndBelow(pct: number): string {
  const v = Math.min(pct, 100) / 100;
  const s = String(Math.round(v * 10000) / 10000);
  return `rnd < ${s.includes(".") ? s : s + ".0"}`;
}

// splitConditions returns each row's rnd condition (null for a row without a share).
export function splitConditions(rows: SplitRow[]): (string | null)[] {
  const cum = new Map<string, number>();
  return rows.map((r) => {
    if (r.split == null) return null;
    const total = (cum.get(r.group) ?? 0) + Math.max(0, r.split);
    cum.set(r.group, total);
    return rndBelow(total);
  });
}

// splitTotals sums the shares of each group, in the order the groups first appear.
export function splitTotals(rows: SplitRow[]): { group: string; total: number }[] {
  const out: { group: string; total: number }[] = [];
  for (const r of rows) {
    if (r.split == null) continue;
    const g = out.find((x) => x.group === r.group);
    if (g) g.total += Math.max(0, r.split);
    else out.push({ group: r.group, total: Math.max(0, r.split) });
  }
  return out;
}
