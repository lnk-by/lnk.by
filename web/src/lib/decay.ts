// Link decay (GET /stats/decay): clicks by the age of their link in days.

/**
 * The half-life of a decay curve: the smallest age by which at least half of the clicks of ages 0..N had
 * happened (byAge[a] = clicks at age a). Clicks older than N (the server's `older`) are not part of the
 * window. null when there are no clicks.
 */
export function halfLife(byAge: number[]): number | null {
  const total = byAge.reduce((a, b) => a + b, 0);
  if (total <= 0) return null;
  let sum = 0;
  for (let a = 0; a < byAge.length; a++) {
    sum += byAge[a];
    if (sum * 2 >= total) return a;
  }
  return byAge.length - 1;
}

/** Cumulative share (0..1) of the window's clicks by each age. */
export function cumulativeShare(byAge: number[]): number[] {
  const total = byAge.reduce((a, b) => a + b, 0);
  let sum = 0;
  return byAge.map((n) => {
    sum += n;
    return total > 0 ? sum / total : 0;
  });
}
