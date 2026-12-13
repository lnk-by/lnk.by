// Initials + a deterministic color for a user avatar, derived from the display name or email —
// so every user gets a stable, recognizable monogram (Google/GitHub style) with no stored image.

export function initials(nameOrEmail: string): string {
  const s = (nameOrEmail || "").trim();
  if (!s) return "?";
  if (s.includes("@")) {
    const local = s.split("@")[0];
    const parts = local.split(/[._+-]+/).filter(Boolean);
    if (parts.length >= 2) return (parts[0][0] + parts[1][0]).toUpperCase();
    return local.slice(0, 2).toUpperCase();
  }
  const parts = s.split(/\s+/).filter(Boolean);
  if (parts.length >= 2) return (parts[0][0] + parts[parts.length - 1][0]).toUpperCase();
  return s.slice(0, 2).toUpperCase();
}

// Stable hue from the seed (use the email so it doesn't change if the display name does).
export function avatarColor(seed: string): string {
  let h = 0;
  for (let i = 0; i < seed.length; i++) h = (Math.imul(h, 31) + seed.charCodeAt(i)) >>> 0;
  return `hsl(${h % 360} 52% 42%)`;
}
