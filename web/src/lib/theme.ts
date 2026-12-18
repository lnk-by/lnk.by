// Theme selection: one of four concrete themes or "system" (follow the OS). The choice is
// persisted in localStorage; the concrete theme is written to <html data-theme> and the CSS
// in index.css swaps the design tokens. "light" needs no block (it is the :root default).

import { t } from "./i18n";

export type ThemeChoice = "system" | "light" | "dark" | "slate" | "midnight";

export const THEME_CHOICES: ThemeChoice[] = ["system", "light", "dark", "slate", "midnight"];

// The theme choices with labels in the current UI language. A function, not a constant: labels are
// translated at render time (the language can change at runtime).
export function themes(): { value: ThemeChoice; label: string }[] {
  return [
    { value: "system", label: t("System (auto)") },
    { value: "light", label: t("Light") },
    { value: "dark", label: t("Dark") },
    { value: "slate", label: t("Slate") },
    { value: "midnight", label: t("Midnight") },
  ];
}

const KEY = "lnkby.theme";
const VALID = new Set<ThemeChoice>(THEME_CHOICES);

function read(): ThemeChoice {
  const v = localStorage.getItem(KEY);
  return v && VALID.has(v as ThemeChoice) ? (v as ThemeChoice) : "system";
}

function systemIsDark(): boolean {
  return window.matchMedia?.("(prefers-color-scheme: dark)").matches ?? false;
}

// The concrete theme to put on <html> (resolves "system" against the OS preference).
function resolved(choice: ThemeChoice): string {
  return choice === "system" ? (systemIsDark() ? "dark" : "light") : choice;
}

function paint(choice: ThemeChoice) {
  document.documentElement.setAttribute("data-theme", resolved(choice));
}

let snapshot: ThemeChoice = read();
const listeners = new Set<() => void>();

function emit() {
  snapshot = read();
  for (const l of listeners) l();
}

// While in "system" mode, follow live OS light/dark changes.
let mediaBound = false;
function bindMedia() {
  if (mediaBound || !window.matchMedia) return;
  mediaBound = true;
  window.matchMedia("(prefers-color-scheme: dark)").addEventListener("change", () => {
    if (read() === "system") paint("system");
  });
}

// Apply the saved theme and wire OS-change following. Call once at startup. (An inline
// script in index.html applies it even earlier to avoid a flash before this runs.)
export function initTheme() {
  paint(snapshot);
  bindMedia();
}

export function getThemeSnapshot(): ThemeChoice {
  return snapshot;
}

export function subscribeTheme(l: () => void): () => void {
  listeners.add(l);
  return () => listeners.delete(l);
}

export function setTheme(choice: ThemeChoice) {
  localStorage.setItem(KEY, choice);
  paint(choice);
  emit();
}
