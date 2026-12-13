// Small monochrome line glyphs for the device / OS / browser breakdowns. Drawn with
// currentColor so they inherit the theme, and kept as simple geometric motifs (recognizable
// alongside their text label) rather than reproductions of trademarked brand logos. Unknown
// buckets fall back to a neutral dot.

type Family = "device" | "os" | "browser";

const S = {
  width: 18,
  height: 18,
  viewBox: "0 0 24 24",
  fill: "none",
  stroke: "currentColor",
  strokeWidth: 1.8,
  strokeLinecap: "round" as const,
  strokeLinejoin: "round" as const,
  "aria-hidden": true,
};

function paths(family: Family, name: string) {
  const dot = <circle cx="12" cy="12" r="3.5" />;
  if (family === "device") {
    switch (name) {
      case "desktop": return <><rect x="3" y="4" width="18" height="12" rx="1" /><path d="M8 20h8M12 16v4" /></>;
      case "tablet": return <><rect x="6" y="3" width="12" height="18" rx="2" /><path d="M12 18h.01" /></>;
      case "mobile": return <><rect x="8" y="2.5" width="8" height="19" rx="2" /><path d="M12 18h.01" /></>;
      case "bot": return <><rect x="5" y="8" width="14" height="11" rx="2" /><path d="M12 8V5M9 13h.01M15 13h.01" /><circle cx="12" cy="4" r="1" /></>;
      default: return dot;
    }
  }
  if (family === "os") {
    switch (name) {
      case "windows": return <><rect x="4" y="4.5" width="6.5" height="6.5" /><rect x="13.5" y="4.5" width="6.5" height="6.5" /><rect x="4" y="13" width="6.5" height="6.5" /><rect x="13.5" y="13" width="6.5" height="6.5" /></>;
      case "macos":
      case "ios": return <><path d="M12 8c-3 0-5 2.2-5 5.5S9 21 12 21s5-4.2 5-7.5S15 8 12 8Z" /><path d="M12 8c0-2 1.4-3.2 3-3.3.2 1.8-1 3.1-3 3.3Z" /></>;
      case "linux": return <><ellipse cx="12" cy="14.5" rx="4.2" ry="5.5" /><circle cx="12" cy="7" r="3" /><path d="M10.5 6.5h.01M13.5 6.5h.01M9.5 20l-1.5 1M14.5 20l1.5 1" /></>;
      case "android": return <><path d="M6 13a6 6 0 0 1 12 0Z" /><path d="M9 9 7.5 7M15 9l1.5-2M10 11h.01M14 11h.01M7 14v4M17 14v4" /></>;
      default: return dot;
    }
  }
  // browser
  switch (name) {
    case "chrome": return <><circle cx="12" cy="12" r="8.5" /><circle cx="12" cy="12" r="3.2" /><path d="M12 3.5v5M19.3 8l-4.4 2.5M4.7 8l4.4 2.5" /></>;
    case "firefox": return <><circle cx="12" cy="12.5" r="8" /><path d="M16.5 7c-1.5-1.3-3.6-1.6-5.3-.8" /></>;
    case "edge": return <><circle cx="12" cy="12" r="8.5" /><path d="M5 11c1-4 5.5-5.5 9-3.5 2 1.2 2.4 3.5.5 4.5H9c-1.5 0-2 2 0 3.5" /></>;
    case "safari": return <><circle cx="12" cy="12" r="8.5" /><path d="m15.5 8.5-2 5.5-5 2 2-5.5 5-2Z" /></>;
    case "opera": return <><ellipse cx="12" cy="12" rx="6" ry="8.3" /></>;
    case "internet_exporer":
    case "ie": return <><circle cx="12" cy="12" r="8.5" /><path d="M7 13.5c1 2.5 7.5 3 10-1M9 9.5h6" /></>;
    default: return <><circle cx="12" cy="12" r="8.5" /><path d="M3.5 12h17M12 3.5c3 2.5 3 14 0 17M12 3.5c-3 2.5-3 14 0 17" /></>; // globe (other)
  }
}

export function Glyph({ family, name }: { family: Family; name: string }) {
  return (
    <svg {...S} className="stat-glyph">
      {paths(family, name)}
    </svg>
  );
}

export type { Family };
