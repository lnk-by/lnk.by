// A small, safe Markdown renderer for the assistant's answers (docs/HELP_ASSISTANT.md). It never produces
// raw HTML: the text is parsed into React elements, so "<script>" is shown as text. Supported: paragraphs,
// "#" headings (shown bold), "-"/"*"/"1." lists, ``` code blocks, **bold**, *italic*, `code` and
// [text](url) links. A link to an in-app path ("/analytics") navigates in the app (onNavigate); http(s) and
// mailto links open in a new tab; any other scheme (javascript:, data:, …) is shown as plain text.
import { Fragment, type ReactNode } from "react";

export type Block =
  | { kind: "p"; text: string }
  | { kind: "h"; text: string }
  | { kind: "ul" | "ol"; items: string[] }
  | { kind: "code"; text: string };

/** Splits Markdown into blocks. */
export function parseBlocks(src: string): Block[] {
  const lines = src.replace(/\r\n?/g, "\n").split("\n");
  const out: Block[] = [];
  let para: string[] = [];
  const flush = () => {
    if (para.length) out.push({ kind: "p", text: para.join(" ") });
    para = [];
  };
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    const trimmed = line.trim();
    if (trimmed.startsWith("```")) {
      flush();
      const code: string[] = [];
      for (i++; i < lines.length && !lines[i].trim().startsWith("```"); i++) code.push(lines[i]);
      out.push({ kind: "code", text: code.join("\n") });
      continue;
    }
    if (trimmed === "") {
      flush();
      continue;
    }
    const h = /^#{1,6}\s+(.*)$/.exec(trimmed);
    if (h) {
      flush();
      out.push({ kind: "h", text: h[1] });
      continue;
    }
    const ul = /^[-*•]\s+(.*)$/.exec(trimmed);
    const ol = /^\d+[.)]\s+(.*)$/.exec(trimmed);
    if (ul || ol) {
      flush();
      const kind = ul ? "ul" : "ol";
      const last = out[out.length - 1];
      const item = (ul ?? ol)![1];
      if (last && last.kind === kind) last.items.push(item);
      else out.push({ kind, items: [item] });
      continue;
    }
    // a continuation line of a list item
    const last = out[out.length - 1];
    if (para.length === 0 && last && (last.kind === "ul" || last.kind === "ol") && /^\s+/.test(line)) {
      last.items[last.items.length - 1] += " " + trimmed;
      continue;
    }
    para.push(trimmed);
  }
  flush();
  return out;
}

export type LinkKind = "app" | "external" | "unsafe";

/** How a link target is treated: in-app path, external http(s)/mailto, or not a link at all. */
export function linkKind(href: string): LinkKind {
  const h = href.trim();
  if (h.startsWith("/") && !h.startsWith("//") && !h.startsWith("/\\")) return "app";
  if (/^(https?:\/\/|mailto:)/i.test(h)) return "external";
  return "unsafe";
}

const INLINE = /(\*\*([^*]+)\*\*|__([^_]+)__|`([^`]+)`|\[([^\]]+)\]\(([^)\s]+)\)|\*([^*\s][^*]*)\*|_([^_\s][^_]*)_)/;

function inline(text: string, onNavigate: (path: string) => void, key = "i"): ReactNode[] {
  const out: ReactNode[] = [];
  let rest = text;
  let n = 0;
  while (rest) {
    const m = INLINE.exec(rest);
    if (!m) {
      out.push(rest);
      break;
    }
    if (m.index > 0) out.push(rest.slice(0, m.index));
    const k = `${key}-${n++}`;
    if (m[2] !== undefined || m[3] !== undefined) out.push(<strong key={k}>{inline(m[2] ?? m[3], onNavigate, k)}</strong>);
    else if (m[4] !== undefined) out.push(<code key={k}>{m[4]}</code>);
    else if (m[5] !== undefined) {
      const label = inline(m[5], onNavigate, k);
      const href = m[6];
      switch (linkKind(href)) {
        case "app":
          out.push(
            <a key={k} href={href} onClick={(e) => { e.preventDefault(); onNavigate(href); }}>{label}</a>,
          );
          break;
        case "external":
          out.push(<a key={k} href={href} target="_blank" rel="noopener noreferrer">{label}</a>);
          break;
        default:
          out.push(<Fragment key={k}>{label}</Fragment>);
      }
    } else out.push(<em key={k}>{inline(m[7] ?? m[8], onNavigate, k)}</em>);
    rest = rest.slice(m.index + m[0].length);
  }
  return out;
}

export function Markdown({ text, onNavigate }: { text: string; onNavigate: (path: string) => void }) {
  return (
    <div className="md">
      {parseBlocks(text).map((b, i) => {
        switch (b.kind) {
          case "h":
            return <p key={i}><strong>{inline(b.text, onNavigate, `b${i}`)}</strong></p>;
          case "code":
            return <pre key={i}><code>{b.text}</code></pre>;
          case "ul":
            return <ul key={i}>{b.items.map((it, j) => <li key={j}>{inline(it, onNavigate, `b${i}-${j}`)}</li>)}</ul>;
          case "ol":
            return <ol key={i}>{b.items.map((it, j) => <li key={j}>{inline(it, onNavigate, `b${i}-${j}`)}</li>)}</ol>;
          default:
            return <p key={i}>{inline(b.text, onNavigate, `b${i}`)}</p>;
        }
      })}
    </div>
  );
}
