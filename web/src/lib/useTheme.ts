import { useSyncExternalStore } from "react";
import { getThemeSnapshot, subscribeTheme, type ThemeChoice } from "./theme";

// Subscribe to the current theme choice so the switcher re-renders on change.
export function useTheme(): ThemeChoice {
  return useSyncExternalStore(subscribeTheme, getThemeSnapshot);
}
