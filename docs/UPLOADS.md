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

- **Why these numbers.** A phone photo is 3–12 MB, so a Free per-file limit of 10 MB accepts a plain photo;
  a PDF brochure is typically 2–20 MB. A page image of a sensible size is ~0.2–1 MB, so 100 MB holds a few hundred images — plenty for a free account,
  while 1 GB / 10 GB leave room for documents on paid plans.
- **100 MB is the platform ceiling** (`entitlement.MaxUploadCeilingMB`): an upload is read into memory and
  an image is decoded, so no plan goes above it (an override above it is refused).
- The per-file limit applies to the file as uploaded. A request whose `Content-Length` is above it is refused
  before its body is read; the body is also read through `http.MaxBytesReader`.
- The quota applies to the **stored** size.
- Errors are `413` with a message that says the sizes: "this file is 22 MB; your plan allows 10 MB per file",
  "storage full: 1.0 GB of 1 GB used, this file needs 2.3 MB — delete images you no longer use or upgrade the plan".
- Two uploads at the same moment may both pass the quota check (it is not locked); the next one is refused.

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

## Not done yet

- A periodic sweep of unreferenced page images (they are released only when a page of the organization is
  saved or deleted).
- On AWS Lambda behind API Gateway a request body is limited to ~6 MB (≈4.5 MB of a binary file once base64
  encoded), below the paid per-file limits; large uploads there need presigned S3 uploads.
