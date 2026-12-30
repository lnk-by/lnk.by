# Bulk import of short links from CSV

Org members create many links at once from a CSV file or pasted rows. The web app has an **Import** button on
the Links view. API clients, including API tokens, call the endpoints directly.

## Endpoints

| Method | Path | |
|---|---|---|
| `GET` | `/shorturls/import/template` | The CSV template (public). |
| `POST` | `/shorturls/import?dryRun=1` | Checks every row and creates nothing. |
| `POST` | `/shorturls/import` | Creates the valid rows and skips the failing ones. |

The CSV can be sent in three ways:

- as the raw body (`Content-Type: text/csv`);
- as a multipart field `file`;
- as JSON `{"csv": "..."}` (the web app uses this).

Query parameters:

- `campaignId`: the campaign for rows with an empty `campaign` cell. The web app sends the campaign selected on
  the Links view.
- `tz`: an IANA zone, such as `Asia/Jerusalem`, for dates that have no offset. The default is UTC. The web app sends
  the browser's zone.
- `format=csv`: returns the per-row results as CSV instead of JSON.

Requires an active org (`X-Org-Id`, or an API token). Superadmins without an org get 403.

```sh
curl -H "Authorization: Bearer $TOKEN" -H "Content-Type: text/csv" \
     --data-binary @links.csv "https://api.example/shorturls/import?dryRun=1"
```

The response is `{dryRun, total, ok, created, exists, failed, warnings[], rows[]}`. Each row is
`{row, target, key, status, code, reason, shortUrl, link}`:

- `row` is the line number in the file; the header is line 1.
- `status` is `ok` (dry run: would be created), `created`, `exists`, or `error`.
- `code` is a stable code for API clients. The web app shows a translated label for it. `reason` is the server's
  English text.

| code | meaning |
|---|---|
| `invalid` | A bad cell (date or number), or the row failed validation (for example, a key with spaces or longer than 32 characters). |
| `invalid_url` | The target is not a public web address: not an absolute `http(s)://` URL (`javascript:`, no `https://`), a host only a private network reaches (`http://wiki`, `localhost`, `*.local`, a private IP; unless the `url.internal_targets` setting allows it), or a domain ending that can't exist (`example.123`). Never counts towards the auto-block. |
| `key_taken` | The key already exists: in another org, or in this org with a different target. |
| `key_duplicate` | The key appears on an earlier line of the same file. |
| `blocked` | URL risk screening refused the target. |
| `plan_limit` | The org's link quota, or a campaign's quota, is reached. |
| `forbidden` | Custom keys are not on the plan, or a brand has reserved the code. |
| `not_found` | The campaign does not exist in this org. |
| `error` | An unexpected failure. |

The status is `201` if at least one link was created. Otherwise it is `200`. A file-level problem returns `400`
with the reason. Examples: no `target` column, too many rows, the file is too large. An unknown `campaignId`
returns `404`.

## File format

- The first line is a header. Columns are matched by name, case-insensitive and in any order. Spaces, `_` and
  `-` in names are ignored.
- The columns mirror the input of `POST /shorturls`:

  | column | aliases | value |
  |---|---|---|
  | `target` **(required)** | url, destination, longUrl, link | An absolute http(s) URL, up to 2048 characters. |
  | `key` | backHalf, shortCode, code, slug, alias | An optional custom code, up to 32 characters, with no spaces or `/ ? # %`. |
  | `campaign` | campaignId, campaignName | A campaign name (case-insensitive) or id in the org. |
  | `validFrom` | start, starts, from | `YYYY-MM-DD`, `YYYY-MM-DD HH:MM[:SS]` (also with `T`) or RFC 3339. A date alone is the start of that day. |
  | `validUntil` | end, expires, expiry, until | Same formats as `validFrom`. A date alone means through the end of that day (23:59:59). The plan's maximum lifetime still caps it. |
  | `totalLimit`, `dailyLimit`, `hourlyLimit` | limit, clickLimit (total) | A whole number ≥ 0. Empty or 0 means unlimited. |

- Unknown columns are ignored and reported in `warnings`. This includes `title` and `tags`: the link model
  has neither.
- The delimiter is detected from the header line. It can be a comma, a semicolon (European Excel) or a tab (a
  paste from a spreadsheet).
- The file must be UTF-8, with or without a BOM. RFC 4180 quoting is supported: quoted delimiters, `""`
  escapes, and newlines inside quotes. Stray quotes are tolerated.
- A file whose first line is a URL is read as a headerless list: each line is one URL, the whole line. A
  comma does not split it. A tab separates the URL from a key, which is what pasting two spreadsheet columns
  produces. This makes it easy to paste a plain list of URLs.

### Commas in URLs

A comma is legal in a URL, for example in map coordinates (`/@32.07,34.78,15z`) or image CDN options
(`/w_400,h_300/`). In a comma-separated file, put such a URL in double quotes:
`"https://maps.example/@32.07,34.78,15z",office`. Excel and Google Sheets add the quotes when they save a CSV,
the template has an example row, and semicolon- or tab-separated files don't need quotes.

An unquoted comma splits the URL into cells. The import catches this where it can:

| What happened | Result |
|---|---|
| The row has more non-empty cells than the header has columns. | Row error, with a hint to quote the URL. |
| The key cell holds `/ ? # % = &`, which is usually the rest of the URL. | Row error that says so. |
| The destination ends in a digit and the next cell looks like a number (`34.78`, `15z`). | Warning naming the line. The row is still valid, because `https://a.example/1` with key `2` is a legitimate row. |

A split that leaves a valid-looking destination and key can't be detected. The dry-run table shows each row's
destination and code, so check it before importing.
- Blank lines are skipped.

## Limits

- At most **1000 data rows** and **1 MiB** of CSV per import (`shorturl.MaxImportRows` and
  `MaxImportBytes`). The whole request may be up to 3 MiB, to allow for multipart and JSON overhead.
- These limits keep an import well inside one synchronous request, including the API Gateway timeout on Lambda.

## How it works

- **Same rules as a single create.** `CreateShortURL` was split into `prepareCreate` and `insert`, and each row
  goes through them. `prepareCreate` does the URL risk screening, the reserved-code check, ownership stamping,
  and the plan's entitlements: custom keys, the org and per-campaign quotas, and the TTL clamp.
  - The only difference for an import is the source of the usage counts. Entitlements and counts are read once,
    and each accepted row is added on top. This lets a dry run project the quota correctly.
- **Checks that only apply to imports.** Before `prepareCreate`, each row is checked for:
  - an absolute http(s) target;
  - the key appearing twice in the file;
  - the key already existing;
  - campaign name/id resolution, scoped to the org.
- **Org quota stops the import.** Once the org-wide quota is hit, every later row is `plan_limit` without
  further checks.
- **Screening.**
  - Every flagged row is logged for superadmin review, in a dry run as well as a real import. A dry run is
    still a submission; otherwise it would be a free oracle.
  - Auto-moderation counts a flagged file as one strike per request, not one per row. This way one messy
    spreadsheet can't auto-block a legitimate user.
  - Before the rows are processed, all distinct targets are screened with 8 workers in parallel. The verdicts
    land in the screener cache, so the sequential pass doesn't spend minutes on paid reputation lookups.
- **Partial success.** A failing row is reported and skipped. Rows are not wrapped in one transaction.
- **Idempotency.** When a row's key already exists in this org with the same target, the row is reported as
  `exists` and not created again. A retried import is therefore harmless for rows with keys. Rows without a key
  get a new generated key on every run, so retrying those creates duplicates. To be safe, use keys or the
  results CSV.
- **Previews.** Previews are captured after the response, in the background. A process-wide limit allows 4
  captures at a time across all imports, so a large import neither blocks the request nor floods outbound
  fetches.
  - A capture that is lost (a restart, or a Lambda frozen after the response) leaves that link without a
    thumbnail. Fill it with the per-link refresh (`POST /shorturls/{id}/preview`, or the 🔄 bulk action) or
    `server/cmd/backfill-previews`.

## Shared validation change

`ShortURL.Validate` now rejects some values that used to fail the insert with a 500. These are:

- custom keys longer than 32 characters, or containing whitespace or `/ ? # %`;
- targets longer than 2048 characters.

This applies to single creates too.

## Not done

- Landing pages, routers and QR designs cannot be set from CSV. Attach them per link afterwards.
- `title` and `tags` are not supported because the link model has neither.
- The server's reasons are in English only. The web app localizes the codes.
- Imports are not asynchronous or resumable beyond 1000 rows. Split bigger files.
- Rows without a key have no retry deduplication.
- Campaigns are not created automatically from names. Unknown names fail their rows.
- Single create still doesn't check that the campaign belongs to the org; it relies on the FK only. Import does
  check this.
