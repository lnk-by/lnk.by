import { useSyncExternalStore } from "react";
import { LANGUAGES, language, languageInfo, setLanguage, subscribe, systemLanguages, t } from "../lib/i18n";

// Language switch: the user's system languages (browser Accept-Language order) first, then every UI
// language alphabetically by its own name. A native <select>, so it is one click and keyboard-friendly.
export function LanguageSelect({ className }: { className?: string }) {
  const lang = useSyncExternalStore(subscribe, language);
  const system = systemLanguages();
  const all = [...LANGUAGES].sort((a, b) => a.native.localeCompare(b.native));
  const label = (code: string) => {
    const l = languageInfo(code);
    return l.code === "en" || l.native === l.english ? l.native : `${l.native} · ${l.english}`;
  };
  return (
    <label className={"theme-switch" + (className ? ` ${className}` : "")} title={t("Language")}>
      <span className="theme-ico" aria-hidden="true">🌐</span>
      <select className="theme-select" aria-label={t("Language")} value={lang} onChange={(e) => void setLanguage(e.target.value)}>
        {system.length > 0 && (
          <optgroup label={t("Your languages")}>
            {system.map((c) => <option key={`s-${c}`} value={c}>{label(c)}</option>)}
          </optgroup>
        )}
        <optgroup label={t("All languages")}>
          {all.map((l) => <option key={l.code} value={l.code}>{label(l.code)}</option>)}
        </optgroup>
      </select>
    </label>
  );
}
