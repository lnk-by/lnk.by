import type { CSSProperties } from "react";
import { countryOptions } from "../lib/countries";
import { t } from "../lib/i18n";

// A country <select> over the ISO-3166 alpha-2 set the stats table supports. Shows "Name (CODE)",
// sorted by name. An empty option (default) means "no selection" — used here to clear a geo hint.
export function CountrySelect({
  value,
  onChange,
  allowEmpty = true,
  emptyLabel,
  className = "filter-select",
  style,
  disabled,
}: {
  value: string;
  onChange: (code: string) => void;
  allowEmpty?: boolean;
  emptyLabel?: string;
  className?: string;
  style?: CSSProperties;
  disabled?: boolean;
}) {
  return (
    <select className={className} style={style} value={value} disabled={disabled} onChange={(e) => onChange(e.target.value)}>
      {allowEmpty && <option value="">{emptyLabel ?? t("— None —")}</option>}
      {countryOptions().map((c) => (
        <option key={c.code} value={c.code}>
          {c.flag} {c.name} ({c.code})
        </option>
      ))}
    </select>
  );
}
