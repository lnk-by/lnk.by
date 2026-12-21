# Link preview (social card)

The card that messengers and social apps (WhatsApp, Telegram, Slack, Facebook, X, LinkedIn…) show for a
shared short link. Code: `shared/service/preview/`.

## Automatic (captured) preview

- **When:** on link create, on target change, on 🔄 refresh (`POST /shorturls/{id}/preview`) and when an
  attached landing page is saved. Stored in `link_preview` (one row per link).
- **Plain link:** fetch the target as a crawler (SSRF-safe), parse Open Graph title / description /
  image / favicon. A real `og:image` is re-hosted and resized to a messenger-safe JPEG (≤1200px, <300 KB)
  at `/landingpages/images/previews/<key>.jpg`. No `og:image` (or the fetch fails) → we render a
  1200×630 card (`card.go`) from the title, description and favicon or a domain monogram.
- **Landing-page link:** a themed card built from the page's content and colours (`landingcard.go`).
- `link_preview.generated` records whether the image is our rendered card (true) or a re-hosted
  `og:image` (false); NULL = captured before migration 0040, treated as generated.

## Custom (editable) preview

The link's creator or an org admin can override the **title**, **description** and **image**
(migration `0040_link_preview_override.sql`, table `link_preview_override`).

- Each field independently: `''` = use the captured value. The effective card is
  `override || captured`, per field (`preview.Apply`).
- Overrides live in their own table, so every automatic re-capture rewrites only `link_preview`;
  the overrides keep winning.
- **Custom image:** uploaded (JPEG/PNG/GIF/WebP, ≤5 MiB), resized by the same pipeline as a captured
  `og:image`, stored at `/landingpages/images/previews/<key>-custom.jpg` (apart from the captured one).
- **Custom text on a generated card:** when the automatic image is our rendered card and there is no
  custom image, the card is drawn with the custom title/description. A text change (or reset) redraws
  the card synchronously and **locally** (`preview.Redraw`): from the captured title/description already
  in `link_preview` and the favicon kept in `link_preview.card_icon` — no fetch of the site, so it works
  when the site is down and never silently picks up changes there (that's the 🔄 refresh's job). The
  captured title/description stay automatic. A re-hosted `og:image` carries no text and is left alone.
  A landing-page link's card is re-rendered from the page (also local). Only a link with no redrawable
  capture (none, or `generated` NULL from before 0040) falls back to a re-capture.
- **Reset:** per field (`PUT` with that field `''`) or all (`DELETE`), which also deletes the custom
  image file.
- **Delete:** deleting the link cascades both rows and removes both image files. The lazy cleanup of an
  expired link (`CleanupExpired`) drops only the captured preview and keeps the owner's overrides.

### API

| Method | Path | Who | |
|---|---|---|---|
| GET | `/shorturls/{id}/preview` | org member | `{automatic, custom, effective, generated}` |
| PUT | `/shorturls/{id}/preview` | creator / org admin | `{title, description, image}`; `image` may only be `''` (remove) or the current custom path (keep) |
| DELETE | `/shorturls/{id}/preview` | creator / org admin | reset all to automatic |
| POST | `/shorturls/{id}/preview/image` | creator / org admin | multipart `file` |
| POST | `/shorturls/{id}/preview` | org member | re-capture the automatic preview; returns the effective one |
| GET | `/link-previews?keys=a,b` | org member | effective previews for the Links list |

## Serving to crawlers

On redirect, a known preview crawler (`IsCrawler`) gets a tiny HTML page with the **effective** OG /
Twitter tags (`preview.Load` → `preview.HTML`) instead of a 302; humans get the redirect. The standalone
server (`shared/httpapi` `/go/:id`) and the AWS redirect lambda (`aws/redirect`) both call `preview.Load`,
so both serve the custom values. Images are root-relative paths made absolute with the request host.

## Web

The link editor (Links → edit) has a **Link preview** section: the card as it will look (image, title,
description, short domain), editable title/description, image upload / replace / back to automatic, and
reset per field or all. The Links list thumbnail shows the effective preview.
