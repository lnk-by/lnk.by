import { BASE } from "../api/client";

const LABELS: Record<string, string> = { google: "Google", github: "GitHub", facebook: "Facebook" };

// Social-login buttons. Each is a full-page navigation to the backend's OAuth start endpoint (the
// flow is browser redirects, not fetch), carrying where to return after sign-in.
export function SocialButtons({ providers, next }: { providers: string[]; next: string }) {
  if (!providers.length) return null;
  return (
    <>
      <div style={{ display: "flex", alignItems: "center", gap: 8, margin: "14px 0", color: "var(--muted)", fontSize: 12.5 }}>
        <span style={{ flex: 1, height: 1, background: "var(--line)" }} /> or <span style={{ flex: 1, height: 1, background: "var(--line)" }} />
      </div>
      <div style={{ display: "grid", gap: 8 }}>
        {providers.map((p) => (
          <a key={p} className="btn btn-ghost" style={{ textAlign: "center" }} href={`${BASE}/auth/oauth/${p}/start?next=${encodeURIComponent(next)}`}>
            Continue with {LABELS[p] ?? p}
          </a>
        ))}
      </div>
    </>
  );
}
