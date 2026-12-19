import { displayName, language, t } from "../lib/i18n";
import { PAGE_LANGS, myLanguages } from "../lib/pageLangs";

// A language's name in the UI language ("Hebrew" / "Иврит" / "עברית").
export const langName = (code: string) => displayName("language", code) ?? code;

// The <option>s of a page-language select, like the app's own language switch: the editing user's
// languages first, then every language alphabetically. exclude drops languages (those a page already
// has); a current value outside PAGE_LANGS is kept so the select can show it.
export function PageLangOptions({ exclude = [], current }: { exclude?: string[]; current?: string }) {
  const all = [...PAGE_LANGS, ...(current && !PAGE_LANGS.includes(current) ? [current] : [])].filter((l) => !exclude.includes(l));
  const mine = myLanguages(language()).filter((l) => all.includes(l));
  const sorted = [...all].sort((a, b) => langName(a).localeCompare(langName(b)));
  return (
    <>
      {mine.length > 0 && (
        <optgroup label={t("Your languages")}>
          {mine.map((l) => <option key={`m-${l}`} value={l}>{langName(l)}</option>)}
        </optgroup>
      )}
      <optgroup label={t("All languages")}>
        {sorted.map((l) => <option key={l} value={l}>{langName(l)}</option>)}
      </optgroup>
    </>
  );
}
