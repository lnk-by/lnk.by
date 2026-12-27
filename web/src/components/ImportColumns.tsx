import { useState, type ReactNode } from "react";
import { t } from "../lib/i18n";
import { localZone } from "../lib/period";

// The CSV import's column reference (docs/CSV_IMPORT.md): one chip per column, in template order. Hovering
// or focusing a chip opens a card with what the column means, the other header names it is recognized
// by, and examples; the date columns list every accepted format. The aliases and formats mirror
// shared/service/shorturl/csvimport.go (columnAliases, parseImportTime). Zone-less dates are read in the
// browser's zone, which the import request sends (api.importShortURLs).

interface Column {
  name: string;
  required?: boolean;
  aliases: string[];
  examples?: string[];
  dates?: "from" | "until";
  about: () => string;
}

const COLUMNS: Column[] = [
  {
    name: "target", required: true, aliases: ["url", "destination", "long url", "link"],
    examples: ["https://example.com/spring-sale", "\"https://maps.example/@32.07,34.78,15z\""],
    about: () => t("Where the link leads: an absolute http(s) URL. Put a URL that contains commas in double quotes."),
  },
  {
    name: "key", aliases: ["slug", "alias", "back half", "short code", "code"],
    examples: ["spring-sale", "Promo_2027"],
    about: () => t("Your own short code. Up to 32 characters, without spaces or / ? # %. Empty: a code is generated."),
  },
  {
    name: "campaign", aliases: ["campaign name", "campaign id"],
    examples: ["Spring sale", "3f6c1a52-…"],
    about: () => t("A campaign of this organization, by name (any case) or id. Empty: the campaign selected on the Links view, if any."),
  },
  {
    name: "validFrom", aliases: ["start", "starts", "from"], dates: "from",
    about: () => t("When the link starts working. Empty: right away."),
  },
  {
    name: "validUntil", aliases: ["end", "expires", "expiry", "until"], dates: "until",
    about: () => t("When the link stops working. Your plan's maximum lifetime still applies. Empty: the default lifetime."),
  },
  {
    name: "totalLimit", aliases: ["limit", "click limit"], examples: ["1000", "0"],
    about: () => t("The most clicks in total. A whole number; empty or 0: unlimited."),
  },
  {
    name: "dailyLimit", aliases: [], examples: ["100"],
    about: () => t("The most clicks per day. A whole number; empty or 0: unlimited."),
  },
  {
    name: "hourlyLimit", aliases: [], examples: ["10"],
    about: () => t("The most clicks per hour. A whole number; empty or 0: unlimited."),
  },
];

function DateFormats({ bound }: { bound: "from" | "until" }) {
  const rows: [string, string][] = [
    [t("Date"), "2027-03-31"],
    [t("Date and time"), "2027-03-31 23:59"],
    [t("With seconds"), "2027-03-31 23:59:30"],
    [t("ISO, with T"), "2027-03-31T23:59"],
    [t("With a time zone (RFC 3339)"), "2027-03-31T23:59:00+02:00"],
  ];
  return (
    <>
      <table className="col-formats">
        <thead><tr><th>{t("Format")}</th><th>{t("Example")}</th></tr></thead>
        <tbody>
          {rows.map(([f, ex]) => (
            <tr key={ex}><td>{f}</td><td><code dir="ltr">{ex}</code></td></tr>
          ))}
        </tbody>
      </table>
      <div className="col-note">
        {bound === "until"
          ? t("A date alone means through the end of that day.")
          : t("A date alone means from the start of that day.")}{" "}
        {t("Without a time zone, times are in your time zone ({zone}). Other formats, such as 31/03/2027, are rejected.", { zone: localZone() })}
      </div>
    </>
  );
}

function Card({ c }: { c: Column }) {
  let examples: ReactNode = null;
  if (c.examples?.length) {
    examples = (
      <div className="col-examples">
        <span className="col-label">{t("Examples:")}</span>
        {c.examples.map((e) => <code key={e} dir="ltr">{e}</code>)}
      </div>
    );
  }
  return (
    <div className="col-tip" role="tooltip">
      <div className="col-tip-head">
        <code dir="ltr">{c.name}</code>
        {c.required && <span className="col-req">{t("required")}</span>}
      </div>
      <p>{c.about()}</p>
      {examples}
      {c.dates && <DateFormats bound={c.dates} />}
      {c.aliases.length > 0 && (
        <div className="col-aliases">
          <span className="col-label">{t("Also recognized as:")}</span> <span dir="ltr">{c.aliases.join(", ")}</span>
        </div>
      )}
    </div>
  );
}

export function ImportColumns() {
  const [open, setOpen] = useState<string | null>(null);
  const shown = COLUMNS.find((c) => c.name === open);
  return (
    <div className="import-cols" onMouseLeave={() => setOpen(null)}>
      <div className="import-cols-intro">
        {t("The first line names the columns, in any order. Only target is required; leave out the others or their cells. Point at a column for examples:")}
      </div>
      <div className="import-cols-chips" dir="ltr">
        {COLUMNS.map((c) => (
          <button
            key={c.name}
            type="button"
            className={"col-chip" + (c.required ? " col-chip-req" : "") + (open === c.name ? " on" : "")}
            aria-expanded={open === c.name}
            onMouseEnter={() => setOpen(c.name)}
            onFocus={() => setOpen(c.name)}
            onBlur={() => setOpen(null)}
            onClick={() => setOpen(open === c.name ? null : c.name)}
          >
            {c.name}{c.required && " *"}
          </button>
        ))}
      </div>
      {shown && <Card c={shown} />}
      <div className="muted import-help">
        {t("Comma, semicolon or tab separated. Unknown columns are ignored.")}
      </div>
    </div>
  );
}
