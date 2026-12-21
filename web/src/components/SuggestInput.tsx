import { useId, useRef, useState, type InputHTMLAttributes } from "react";
import { filterSuggestions } from "../lib/utm";

/**
 * A text input with a suggestion list (free text is always allowed). The list opens on a click in the
 * field, on Ctrl+Space and on ArrowDown (showing every suggestion), and while typing (showing the ones
 * that contain the typed text anywhere, so the user doesn't need to know how a value starts).
 * ↑/↓ move, Enter or a click picks, Escape/Tab/blur close.
 */
export function SuggestInput({
  value,
  onChange,
  suggestions,
  ...rest
}: {
  value: string;
  onChange: (v: string) => void;
  suggestions: string[];
} & Omit<InputHTMLAttributes<HTMLInputElement>, "value" | "onChange">) {
  const listId = useId();
  const [open, setOpen] = useState(false);
  const [all, setAll] = useState(false); // opened explicitly → show everything, not just matches
  const [hi, setHi] = useState(-1);
  const inputRef = useRef<HTMLInputElement>(null);

  const items = all ? suggestions : filterSuggestions(suggestions, value);
  const shown = open && items.length > 0 && !rest.disabled;

  const openAll = () => {
    setAll(true);
    setOpen(true);
    setHi(Math.max(0, suggestions.indexOf(value)));
  };
  const pick = (v: string) => {
    onChange(v);
    setOpen(false);
    setHi(-1);
  };

  return (
    <div className="suggest">
      <input
        {...rest}
        ref={inputRef}
        value={value}
        role="combobox"
        aria-autocomplete="list"
        aria-expanded={shown}
        aria-controls={listId}
        aria-activedescendant={shown && hi >= 0 ? `${listId}-${hi}` : undefined}
        autoComplete="off"
        onChange={(e) => {
          onChange(e.target.value);
          setAll(false);
          setOpen(true);
          setHi(-1);
        }}
        onMouseDown={() => (shown ? setOpen(false) : openAll())}
        onBlur={() => setOpen(false)}
        onKeyDown={(e) => {
          if ((e.ctrlKey || e.metaKey) && (e.key === " " || e.code === "Space")) {
            e.preventDefault();
            openAll();
            return;
          }
          if (e.key === "ArrowDown") {
            e.preventDefault();
            if (!shown) openAll();
            else setHi((h) => (h + 1) % items.length);
          } else if (e.key === "ArrowUp" && shown) {
            e.preventDefault();
            setHi((h) => (h <= 0 ? items.length - 1 : h - 1));
          } else if (e.key === "Enter" && shown && hi >= 0) {
            e.preventDefault();
            pick(items[hi]);
          } else if (e.key === "Escape" && shown) {
            e.stopPropagation(); // close the list, not the dialog around it
            setOpen(false);
          } else if (e.key === "Tab") {
            setOpen(false);
          }
        }}
      />
      {shown && (
        <ul className="suggest-list" id={listId} role="listbox">
          {items.map((s, i) => (
            <li
              key={s}
              id={`${listId}-${i}`}
              role="option"
              aria-selected={i === hi}
              className={i === hi ? "active" : undefined}
              dir="ltr"
              // mousedown, not click: picking must happen before the input's blur closes the list
              onMouseDown={(e) => {
                e.preventDefault();
                pick(s);
              }}
              onMouseEnter={() => setHi(i)}
            >
              {s}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
