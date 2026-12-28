# Uploads

Files an organization uploads — page images (`POST /images`) and custom link-preview images
(`POST /shorturls/:id/preview/image`) — are limited per plan and counted against the organization's storage.

## Limits

Two entitlement capabilities (docs/ENTITLEMENTS.md), composable in the plan composer (docs/BILLING.md):

| Plan | `max_upload_mb` (largest file) | `storage_mb` (total) |
|------|-------------------------------|----------------------|
| Free (0) | 10 MB | 100 MB |
| Starter (1) | 25 MB | 1 GB |
| Pro (2) | 50 MB | 10 GB |
| Enterprise (3) | 100 MB | unlimited (-1) |

- **Why these numbers.** A phone photo is 3–12 MB, so a Free per-file limit of 10 MB accepts a plain photo
  (stored shrunk to a few hundred KB, see "Image sizing"); a PDF brochure is typically 2–20 MB. A page image of a sensible size is ~0.2–1 MB, so 100 MB holds a few hundred images — plenty for a free account,
  while 1 GB / 10 GB leave room for documents on paid plans.
- **100 MB is the platform ceiling** (`entitlement.MaxUploadCeilingMB`): an upload is read into memory and
  an image is decoded, so no plan goes above it (an override above it is refused).
- The per-file limit applies to the file as uploaded. A request whose `Content-Length` is above it is refused
  before its body is read; the body is also read through `http.MaxBytesReader`.
- The quota applies to the **stored** size (after an image was shrunk).
- Errors are `413` with a message that says the sizes: "this file is 22 MB; your plan allows 10 MB per file",
  "storage full: 1.0 GB of 1 GB used, this file needs 2.3 MB — delete images you no longer use or upgrade the plan".
- Two uploads at the same moment may both pass the quota check (it is not locked); the next one is refused.

## Image sizing

A page image (`POST /images`) is shrunk before it is stored (`landingpage.ShrinkImage`, pure Go):

- **Dimensions first.** The header is read (`image.DecodeConfig`) and an image above 50 megapixels is
  refused before it is decoded (a "decompression bomb" — a small file that decodes to gigabytes).
- **Upright.** A JPEG is turned by its EXIF orientation (phones store photos sideways plus a flag).
- **At most 2048 px on the longest side** (Catmull-Rom): sharp on a 2× screen up to 1024 CSS px wide, more
  than a page photo, logo or avatar needs. One size for every field — the upload doesn't know whether the
  image is an avatar or a hero photo, and 2048 px of JPEG is already only a few hundred KB.
- **Re-encoded without metadata** (EXIF incl. GPS position, XMP, IPTC, text chunks): JPEG quality 85 for a
  photo (a JPEG upload); PNG for an image with transparency; for other opaque images (PNG, WebP, still GIF)
  JPEG only when it is at most half the PNG — photos — so logos and screenshots keep their sharp edges.
  WebP is decoded with `golang.org/x/image/webp` and stored as JPEG/PNG (there is no pure-Go WebP encoder
  worth its speed).
- **Never bigger.** When the re-encoded file isn't smaller and the image needed neither scaling nor turning,
  the original is kept — with its metadata removed losslessly (JPEG APP1/APP13/comment segments, PNG
  eXIf/tEXt/zTXt/iTXt/tIME chunks; a WebP with EXIF/XMP is re-encoded instead).
- **Kept as they are:** SVG and animated GIF (re-encoding would keep only the first frame); only the size
  limits apply to them.
- A 48 MP photo takes ~3 s to shrink on a laptop.

The custom link-preview image (and a re-hosted og:image) already went through its own resize (≤1200 px
JPEG, <300 KB); it now also gets the dimension check and the EXIF orientation.

Images stored before this change are not reprocessed.

## Usage

`upload` (migration 0049) has one row per stored file: `store_key`, `organization_id`, `bytes`, `kind`
(`image` | `preview`), `created_at`. Usage is `SUM(bytes)`; `GET /organizations/:id/storage` returns
`{usedBytes, storageMb, maxUploadMb}` to any member, shown in Settings → Plan ("Storage: 120 MB of 1 GB").

A file stops counting when it is deleted:

- **Page images.** After a page is saved or deleted, the organization's page images that no page refers to
  any more (any organization's page config, so a copied page keeps them) and that are older than a day are
  deleted from the store and stop counting. The day of grace is there because the editor uploads an image
  before the page is saved; an image uploaded and never saved is cleaned up by a later save/delete.
- **Custom preview image.** Replacing it counts the new size instead of the old one; removing it (or the
  link) deletes the row.
- **Organization deletion** deletes the organization's uploaded files (the rows go with the organization).
  Moving an organization's content to another organization moves its uploads, which then count there.

Not counted:

- **Re-hosted link-preview thumbnails** (`landingpages/images/previews/<key>.jpg`): the platform makes them
  from the target's og:image or draws a card; the user didn't upload anything and can't delete them.
- **CSV imports**: read and discarded, never stored (their own 1 MiB limit).
- **Files stored before migration 0049** have no row, so they don't count. Counting starts from now rather
  than backfilling by listing the store: there are few such files before production, listing S3 per
  organization needs a one-off job, and charging old files against a new quota could lock an organization
  out of uploading at deploy time. Their rows can be backfilled later if needed.

## Documents (PDF brochures)

A brochure's PDF and its rendered page images are one upload (kind `document`) with their total size;
see docs/BROCHURE.md.

## Not done yet

- A periodic sweep of unreferenced page images (they are released only when a page of the organization is
  saved or deleted).

## Direct uploads (S3)

On AWS the API runs behind API Gateway + Lambda, which caps a request body at ~6 MB (≈4.5 MB of a binary file
once base64 encoded) — below the paid per-file limits. So with an S3 page store the browser sends the file
**straight to the bucket** with a short-lived presigned URL, and the API only finishes it:

1. `POST /uploads` `{purpose, ref?, filename, size, contentType}` (signed-in, active organization). The size is
   checked against the plan's per-file limit (413), and — for a purpose stored as it is uploaded — against the
   storage quota. With an S3 store the answer is `201 {direct: true, id, url, method: "PUT", headers, expiresAt}`:
   a presigned PUT to `uploads/staging/<org>/<id>`, signed with the API lambda's own role credentials
   (`s3.NewPresignClient`, `aws/s3client/presign.go`), valid 15 minutes. **Content-Length and Content-Type are
   signed**, so S3 refuses a body of another size than declared (the client can't declare 1 KB and send 1 GB)
   or another type. No checksum is signed (a browser can't compute the SDK's CRC32 header).
2. The browser PUTs the file to `url` with `headers` (just `Content-Type`; the browser sets `Content-Length`
   itself), reporting progress.
3. `POST /uploads/:id/complete`: the API checks the staged object (`HeadObject`: present — else 409 and the
   upload stays pending; of the declared size; within the per-file limit), reads it, deletes it, and runs the
   purpose's processing **exactly as for a posted file** — for an image, shrink + quota + store + count, answering
   `201 {path}` like `POST /images`.

With a filesystem store (the standalone server, `PAGE_STORE` unset) `POST /uploads` answers `200 {direct: false}`
and the client posts the file to `POST /uploads/file?purpose=…&ref=…` (multipart `file`) instead. The web app's
one helper, `uploadFile(file, purpose, {ref, onProgress})` in `web/src/api/client.ts`, does all of this; every
upload in the app (page images in the editor and its fields, a link's custom preview image) goes through it.
The older endpoints `POST /images` and `POST /shorturls/:id/preview/image` stay for API clients and run the
same processing.

**Pending uploads** are rows of `upload_pending` (migration 0050): organization, purpose, ref, staging key,
file name, declared size and type, `expires_at` (2 hours: room for a slow upload of the largest file). Completing
takes the row (a `DELETE`), so an upload completes **once**; another organization's, an unknown or an already
completed upload is 404 (indistinguishable on purpose); an expired one is 400 and dropped. Once taken, any
refusal (wrong size, invalid image, quota) ends the upload and deletes the staged file: the client starts over.
A table rather than sealed state because the server must also know, after the fact, which staged objects to
delete, and a single-use claim needs a row to delete anyway.

**Staged files never completed** are removed twice over: the periodic preview-refresh job (the lambda
`aws_preview_refresh` / the server's `PREVIEW_REFRESH_INTERVAL` loop, which already holds the page store)
deletes expired rows and their staged objects (`landingpage.SweepStagedUploads`), and the bucket's lifecycle rule
expires everything under `uploads/staging/` after a day (also abandoned multipart uploads), so nothing lingers even
if the job doesn't run. `uploads/staging/` is not under a publicly readable prefix (docs/AWS_S3.md): a staged
file can't be fetched by anyone but the API.

The bucket needs a **CORS rule** letting the web app's origin `PUT` (only `PUT`, only the `Content-Type`
header): `manage-infra.yml` sets it from the `APP_BASE_URL` variable (comma-separated for several origins),
and docs/AWS_S3.md has the one-off command for an existing bucket. IAM: the API role's existing page-store grants
(`Get/Put/DeleteObject` on `S3_BUCKET/*`) cover presigning, `HeadObject` and the delete (docs/AWS_IAM.md).

Limits that remain: the API still reads the staged file into memory (as a posted one) — up to the 100 MB
ceiling, so the API lambda needs memory for it (an image is also decoded); a presigned URL signed with the
lambda's temporary role credentials stops working when those expire, which can be sooner than 15 minutes
after a cold start late in the session (the client just starts again).

### Adding an upload purpose

A purpose is one function that processes the received bytes and writes the response; both paths (direct and
multipart) call it. Register it in `shared/httpapi/uploads.go`'s `init`:

```go
registerUploadPurpose("document", uploadPurpose{Process: processDocumentUpload})
```

with `func processDocumentUpload(c *gin.Context, f uploadedFile)` (`f.Org`, `f.Filename`, `f.Content`, `f.Ref`)
that validates and stores the file (`landingpage.CheckStorage` + store + `landingpage.RecordUpload`) and calls
`respond`. Options: `Shrinks: true` when the stored file is smaller than the upload (images), so the quota is
not checked up front on the declared size; `Authorize: func(c, ref) bool` when the caller's right depends on
`ref` (checked before anything is uploaded; check again in `Process`). The web app then calls
`uploadFile(file, "document")`; add the purpose to `UploadPurpose` in `client.ts` and to the purpose list in
`openapi.yaml` (`POST /uploads`).
