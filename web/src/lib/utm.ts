// UTM helpers for the link editor (docs/UTM.md). The query is edited as text — pairs are replaced in
// place and the rest of the URL is kept byte-for-byte — so editing one tag never re-encodes the others.
// previewMerge mirrors the server's merge (shared/service/utm) for the "Visitors will land on…" line.

export const UTM_MAIN = ["utm_source", "utm_medium", "utm_campaign"] as const;
export const UTM_MORE = ["utm_term", "utm_content"] as const;
export type UtmKey = (typeof UTM_MAIN)[number] | (typeof UTM_MORE)[number];

export type Passthrough = "inherit" | "on" | "off";

interface Parts {
  base: string; // scheme://host/path
  pairs: string[]; // raw "k=v" pairs (empty ones dropped)
  frag: string; // "" or "#…"
}

function split(url: string): Parts {
  const hashAt = url.indexOf("#");
  const frag = hashAt >= 0 ? url.slice(hashAt) : "";
  const noFrag = hashAt >= 0 ? url.slice(0, hashAt) : url;
  const qAt = noFrag.indexOf("?");
  const base = qAt >= 0 ? noFrag.slice(0, qAt) : noFrag;
  const query = qAt >= 0 ? noFrag.slice(qAt + 1) : "";
  return { base, pairs: query.split("&").filter(Boolean), frag };
}

function join(p: Parts): string {
  return p.base + (p.pairs.length ? "?" + p.pairs.join("&") : "") + p.frag;
}

function decode(s: string): string {
  try {
    return decodeURIComponent(s.replace(/\+/g, " "));
  } catch {
    return s;
  }
}

const keyOf = (pair: string) => decode(pair.split("=")[0]);

/** Whether tags can be added to url: an absolute http(s) URL. */
export function isWebUrl(url: string): boolean {
  return /^https?:\/\/[^/?#\s]+/i.test(url.trim());
}

/** The value of a query parameter of url ("" when absent). */
export function getParam(url: string, key: string): string {
  const pair = split(url).pairs.find((p) => keyOf(p) === key);
  if (!pair) return "";
  const eq = pair.indexOf("=");
  return eq >= 0 ? decode(pair.slice(eq + 1)) : "";
}

/** url with key set to value (replacing it in place), or removed when value is empty. */
export function setParam(url: string, key: string, value: string): string {
  const p = split(url);
  const enc = encodeURIComponent(key) + "=" + encodeURIComponent(value);
  const i = p.pairs.findIndex((x) => keyOf(x) === key);
  if (!value) {
    if (i >= 0) p.pairs.splice(i, 1);
  } else if (i >= 0) {
    p.pairs[i] = enc;
  } else {
    p.pairs.push(enc);
  }
  return join(p);
}

const SIGNATURE_KEYS = new Set(["x-amz-signature", "x-goog-signature", "signature", "key-pair-id"]);
const SIG_COMPANIONS = ["se", "sv", "expires", "exp"];

/** Mirrors the server's signed-URL heuristic: such targets never get parameters added. */
export function looksSigned(url: string): boolean {
  const keys = new Set(split(url).pairs.map((p) => keyOf(p).toLowerCase()));
  for (const k of keys) if (SIGNATURE_KEYS.has(k)) return true;
  return keys.has("sig") && SIG_COMPANIONS.some((c) => keys.has(c));
}

/** Where a click carrying params lands when passthrough is on: target values win; signed targets are untouched. */
export function previewMerge(target: string, params: Record<string, string>): string {
  if (!isWebUrl(target) || looksSigned(target)) return target;
  const present = new Set(split(target).pairs.map(keyOf));
  let out = target;
  for (const k of Object.keys(params).sort()) {
    if (!present.has(k) && params[k]) out = setParam(out, k, params[k]);
  }
  return out;
}
