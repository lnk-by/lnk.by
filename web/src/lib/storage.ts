import { t } from "./i18n";

const MB = 1 << 20;

// A size as people read it: 350 KB, 4.2 MB, 22 MB, 1.5 GB (mirrors the server's messages).
export function formatBytes(n: number): string {
  if (n >= 1 << 30) return t("{n} GB", { n: (n / (1 << 30)).toFixed(1) });
  if (n >= 10 * MB) return t("{n} MB", { n: Math.round(n / MB) });
  if (n >= MB) return t("{n} MB", { n: (n / MB).toFixed(1) });
  if (n >= 1024) return t("{n} KB", { n: Math.round(n / 1024) });
  return t("{n} bytes", { n });
}

// A quota in MB: 100 MB, 1 GB, 10 GB; -1 = unlimited.
export function formatQuotaMb(mb: number): string {
  if (mb < 0) return t("unlimited");
  if (mb >= 1024) return t("{n} GB", { n: mb % 1024 === 0 ? mb / 1024 : (mb / 1024).toFixed(1) });
  return t("{n} MB", { n: mb });
}
