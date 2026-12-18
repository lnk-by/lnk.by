import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { t } from "../lib/i18n";

export interface ConfirmOptions {
  title: string;
  body?: ReactNode;
  confirmLabel?: string;
  cancelLabel?: string;
  danger?: boolean;
}

type ConfirmFn = (opts: ConfirmOptions) => Promise<boolean>;

const ConfirmContext = createContext<ConfirmFn>(() => Promise.resolve(false));

/** Returns an async confirm() that resolves true if the user confirms. */
export function useConfirm(): ConfirmFn {
  return useContext(ConfirmContext);
}

// --- prompt (ask for a line of text, e.g. a moderation reason) ---

export interface PromptOptions {
  title: string;
  body?: ReactNode;
  label?: string;
  placeholder?: string;
  confirmLabel?: string;
  danger?: boolean;
  defaultValue?: string;
  required?: boolean;
}

type PromptFn = (opts: PromptOptions) => Promise<string | null>;

const PromptContext = createContext<PromptFn>(() => Promise.resolve(null));

/** Returns an async prompt() that resolves the entered text, or null if cancelled. */
export function usePrompt(): PromptFn {
  return useContext(PromptContext);
}

export function ConfirmProvider({ children }: { children: ReactNode }) {
  const [opts, setOpts] = useState<ConfirmOptions | null>(null);
  const resolver = useRef<((ok: boolean) => void) | null>(null);
  const [promptOpts, setPromptOpts] = useState<PromptOptions | null>(null);
  const promptResolver = useRef<((v: string | null) => void) | null>(null);

  const confirm = useCallback<ConfirmFn>((o) => {
    setOpts(o);
    return new Promise<boolean>((resolve) => {
      resolver.current = resolve;
    });
  }, []);

  const settle = useCallback((ok: boolean) => {
    resolver.current?.(ok);
    resolver.current = null;
    setOpts(null);
  }, []);

  const prompt = useCallback<PromptFn>((o) => {
    setPromptOpts(o);
    return new Promise<string | null>((resolve) => {
      promptResolver.current = resolve;
    });
  }, []);

  const settlePrompt = useCallback((v: string | null) => {
    promptResolver.current?.(v);
    promptResolver.current = null;
    setPromptOpts(null);
  }, []);

  return (
    <ConfirmContext.Provider value={confirm}>
      <PromptContext.Provider value={prompt}>
        {children}
        {opts && <ConfirmDialog opts={opts} onSettle={settle} />}
        {promptOpts && <PromptDialog opts={promptOpts} onSettle={settlePrompt} />}
      </PromptContext.Provider>
    </ConfirmContext.Provider>
  );
}

function PromptDialog({ opts, onSettle }: { opts: PromptOptions; onSettle: (v: string | null) => void }) {
  const [value, setValue] = useState(opts.defaultValue ?? "");
  const inputRef = useRef<HTMLTextAreaElement>(null);

  useEffect(() => {
    inputRef.current?.focus();
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onSettle(null);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onSettle]);

  const canSubmit = !opts.required || value.trim() !== "";

  return (
    <div className="modal-overlay" onClick={() => onSettle(null)}>
      <div className="modal confirm-modal" role="dialog" aria-modal="true" aria-label={opts.title} onClick={(e) => e.stopPropagation()}>
        <div className="confirm-body">
          <h2>{opts.title}</h2>
          {opts.body && <div className="confirm-text">{opts.body}</div>}
          <label className="sched-field" style={{ marginTop: 6 }}>
            {opts.label && <span>{opts.label}</span>}
            <textarea
              ref={inputRef}
              className="fld-input"
              rows={3}
              placeholder={opts.placeholder}
              value={value}
              onChange={(e) => setValue(e.target.value)}
              style={{ resize: "vertical" }}
            />
          </label>
        </div>
        <div className="confirm-actions">
          <button className="btn btn-ghost" onClick={() => onSettle(null)}>{t("Cancel")}</button>
          <button
            className={"btn " + (opts.danger ? "btn-danger" : "btn-primary")}
            disabled={!canSubmit}
            onClick={() => onSettle(value.trim())}
          >
            {opts.confirmLabel ?? t("OK")}
          </button>
        </div>
      </div>
    </div>
  );
}

function ConfirmDialog({
  opts,
  onSettle,
}: {
  opts: ConfirmOptions;
  onSettle: (ok: boolean) => void;
}) {
  const okRef = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    okRef.current?.focus();
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onSettle(false);
      else if (e.key === "Enter") onSettle(true);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onSettle]);

  return (
    <div className="modal-overlay" onClick={() => onSettle(false)}>
      <div
        className="modal confirm-modal"
        role="alertdialog"
        aria-modal="true"
        aria-label={opts.title}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="confirm-body">
          <h2>{opts.title}</h2>
          {opts.body && <div className="confirm-text">{opts.body}</div>}
        </div>
        <div className="confirm-actions">
          <button className="btn btn-ghost" onClick={() => onSettle(false)}>
            {opts.cancelLabel ?? t("Cancel")}
          </button>
          <button
            ref={okRef}
            className={"btn " + (opts.danger ? "btn-danger" : "btn-primary")}
            onClick={() => onSettle(true)}
          >
            {opts.confirmLabel ?? t("Confirm")}
          </button>
        </div>
      </div>
    </div>
  );
}
