# Brochure pages (PDF)

A **Brochure** page shows an uploaded PDF, such as a museum guide, as a mobile-friendly page. Each language
of the page can have its own PDF. The person who makes the page only uploads the PDF; nothing to lay out.

## How it works

- **Upload:** purpose `document` of the generic uploads (`POST /uploads` → direct to S3 when the page
  store is S3, then `/uploads/:id/complete`; docs/UPLOADS.md), or `POST /documents` (multipart `file`). The server renders the PDF before answering:
  - every page as JPEG at three widths (480 / 960 / 1440 px), quality 80;
  - the page's text, for screen readers and search engines;
  - its web links (`http(s)`, `mailto`, `tel`; anything else, e.g. `javascript:`, is dropped), as areas
    in percent of the page.

  The files, and the PDF itself when it's kept for the download (see "PDF size"), go to
  `landingpages/images/<org>/doc-<uuid>/`. The answer
  is the **document**: a JSON string the page's `document` field keeps (`landingpage.Document`: folder,
  file name, size, widths, and per page its size in points, text and links). A string, so a
  per-language `document@<lang>` works like any translated text; a language without its own PDF shows the
  default language's.
- **Rendering engine:** PDFium (Chrome's PDF engine) compiled to WebAssembly, run in-process by
  [go-pdfium](https://github.com/klippa-app/go-pdfium) on wazero (`shared/service/pdfdoc`). Pure Go, no
  cgo, no external program; the same on the standalone server and on Lambda. About 0.1–0.5 s a page
  (the samples: 1–5 pages in 0.2–3 s). It's started once per process (3–4 s the first time; the compiled
  module is cached in `$PDFIUM_CACHE_DIR`, default `<tmp>/lnkby-pdfium-cache`, ~0.1 s afterwards).
- **The page** (`layouts/brochure.gohtml`): a sticky title bar with the download button (shown only when
  `pdfDownload` is on, the PDF was kept and the label isn't blank), then the pages stacked, sized to the screen (`srcset`, so a phone loads the 480/960 px
  images), lazy-loaded after the first two, with the links as tappable areas over the image and the text
  hidden visually but read by screen readers. Pinch-zoom is the browser's own. No JavaScript.
- **Link preview card:** the first page (`PreviewContent`).
- **Editor:** the `document` field type: Upload / Replace / Remove PDF, a thumbnail of the first page, its
  file name, pages and size. In another language: "shows the default language's PDF until you upload one".
  In the preview, clicking the empty placeholder picks a PDF too, and a PDF can be dropped anywhere on the
  editor (also to replace one; a full-page overlay shows while dragging over the preview); the upload's
  progress and "Rendering pages…" show over the preview. In
  a translation, the dropped PDF is that language's.

## PDF size

Visitors see the page images; the PDF itself is needed only for the download button, and it is often the
biggest part (a scanned 40 MB brochure has 1–3 MB of page images). So:

- **"Let visitors download the PDF (uses more storage)"** (`pdfDownload`, a checkbox: `"on"` / `"off"`,
  off for new pages). It decides at upload: on → the upload carries `ref=download` (`POST /uploads` body,
  `POST /uploads/file?ref=`, `POST /documents?ref=`) and the PDF is kept; off → only the page images are
  stored and the document says `noDownload: true`. The storage quota counts what is stored.
  - Turning it on after an upload without the PDF: the editor says to upload the PDF again (the PDF is
    gone; there is nothing to bring back).
  - Turning it off after an upload with the PDF hides the button; the stored PDF stays (and keeps
    counting) until the PDF is replaced or removed.
- **A kept PDF is cleaned up losslessly** first (`pdfdoc.Optimize`, [pdfcpu](https://github.com/pdfcpu/pdfcpu),
  pure Go, Apache-2.0): duplicate fonts, images and page contents and unused objects go, objects are packed
  into compressed object streams. Typically 5–30% off an exported PDF (Word, InDesign, Canva), almost
  nothing off a scan: it doesn't resample images. The result is stored only when smaller, and it is read
  back once to make sure it opens; any failure (a PDF pdfcpu can't read, 20 s timeout) keeps the original —
  the upload never fails because of it. Rendering always uses the uploaded PDF. pdfcpu runs with its
  stateless configuration (the default one writes a config file to the home directory, which Lambda can't).
- Not done: real compression (downsampling images inside the PDF) needs Ghostscript or similar — an
  external program, awkward on Lambda; not worth it at this scale.

## Limits and safety

- The PDF must fit the plan's per-file limit (`max_upload_mb`), and the PDF plus its images the
  organization's storage (`storage_mb`, docs/UPLOADS.md). The document counts as **one** upload row (kind
  `document`, keyed by its folder) with the total size; when no page refers to it any more (after the
  1-day grace), the folder's files are deleted with it, like page images.
- At most **60 pages**; a page image at most 12,000 px tall (a very tall page is rendered narrower).
  One document renders at a time per process; 3 minutes at most (checked between pages).
- The PDF engine runs in the WebAssembly sandbox with **no file system** (it gets the bytes only).
- Not a PDF, a password-protected PDF, an unreadable one, too many pages → 400 with a clear message.
- A page's `document` can only point at the platform's own document folders (`ParseDocument`): a
  hand-edited config can't make a page load images from elsewhere.

## Not done yet

- **AWS:**
  - the S3 bucket's CORS and staging lifecycle and `APP_BASE_URL` (docs/UPLOADS.md, docs/AWS_S3.md);
  - the API Lambda needs more memory (PDFium ~250 MB while rendering; 1024 MB recommended, also faster
    CPU) and a timeout above the longest render (60 s+); `PDFIUM_CACHE_DIR` can stay in `/tmp`;
  - the binary grows by ~11 MB (PDFium's WebAssembly).
- **Private pages:** like page images, a brochure's files stay in public storage under unguessable names
  when its page goes behind a password (docs/LINK_PASSWORD.md, "Not covered").
- Rendering in the background with a "processing…" state (now the upload waits; fine up to ~60 pages).
- In-document "go to page" links (dropped); page rotation/crop-box offsets for link areas; WebP images
  (~15–20% smaller; needs cgo or a slower pure-Go encoder).
- Text search inside the brochure; a page thumbnails strip.
