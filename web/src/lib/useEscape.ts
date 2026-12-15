import { useEffect } from "react";

// useEscape calls handler when the Escape key is pressed. Use it in modal/popup components so Esc
// closes them, matching the overlay-click behaviour.
export function useEscape(handler: () => void, active = true) {
  useEffect(() => {
    if (!active) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") handler();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [handler, active]);
}
