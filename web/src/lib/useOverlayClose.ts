import { useRef, type MouseEvent } from "react";

// Overlay props for a modal that dismisses on a click outside — but ONLY when the press both starts
// and ends on the overlay itself. Without this, a drag that begins inside the modal (e.g. selecting
// text in an input) and releases over the overlay fires a `click` on the overlay (their common
// ancestor) and wrongly closes the modal. Spread onto the `.modal-overlay` element.
export function useOverlayClose(onClose: () => void) {
  const pressedOverlay = useRef(false);
  return {
    onMouseDown: (e: MouseEvent) => {
      pressedOverlay.current = e.target === e.currentTarget;
    },
    onClick: (e: MouseEvent) => {
      if (pressedOverlay.current && e.target === e.currentTarget) onClose();
    },
  };
}
