import { Fragment, type ReactNode } from "react";

// rich renders a translated sentence whose {placeholders} are React nodes (<strong>, <code>, a link…), so
// the translator gets the whole sentence and can move the pieces: rich(t("Sent to {email}."), { email: <b>…</b> }).
// t() without vars leaves the {placeholders} in place; an unknown placeholder stays as text.
export function rich(s: string, parts: Record<string, ReactNode>): ReactNode[] {
  return s.split(/\{(\w+)\}/).map((p, i) => (i % 2 ? <Fragment key={i}>{p in parts ? parts[p] : `{${p}}`}</Fragment> : p));
}
