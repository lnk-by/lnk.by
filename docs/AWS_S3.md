# AWS: the public S3 bucket (`S3_BUCKET`)

The bucket serves what visitors and crawlers fetch directly. It is public for **reading those prefixes
only**:

| Prefix | Contents | Public read |
|---|---|---|
| `ui/` | the legacy static UI and its `env-config.json` (region, API id, Cognito client id: not secret) | yes |
| `landingpages/pages/` | published landing pages (baked HTML) | yes |
| `landingpages/images/` | page images (`<org>/…`) and link-preview thumbnails (`previews/<key>.jpg`) | yes |
| `landingpages/templates/` | page templates (the server reads them through its role) | yes (harmless) |
| `landingpages/private/` | pages behind a link's password, served by the app (docs/LINK_PASSWORD.md) | **no** |
| `uploads/staging/` | direct uploads before the API processes them (docs/UPLOADS.md); expired after a day by a lifecycle rule | **no** |
| anything else | e.g. legacy `landingpages/conf/` (configs now live in the database) | no |

No public listing (it would reveal every page id, organization id and short-link key, the last through the
preview file names, password-protected links included) and no public write. Public access comes from the
bucket policy only: `BlockPublicAcls` and `IgnorePublicAcls` are on (nothing uses ACLs). The lambdas use
their own roles (docs/AWS_IAM.md). Archives (`CLICK_ARCHIVE`, `AUDIT_ARCHIVE`) belong in a separate, private
bucket.

`manage-infra.yml` sets this when it creates the bucket. Until December 2026 it granted public **read and
list on the whole bucket** and public **write on `landingpages/conf/*`**: a bucket created before then needs
the one-off update below.

## One-off update of an existing bucket

Run with credentials that may change the bucket (not from CI):

```sh
BUCKET=<the S3_BUCKET value>
REGION=<the AWS_REGION value>

# 1. Anything uploaded through the old public write? Expect nothing, or only old page configs. Look at
#    anything else (and its upload time) before deleting it.
aws s3 ls "s3://$BUCKET/landingpages/conf/" --recursive --human-readable

# 2. Keep the current policy, to compare or roll back.
aws s3api get-bucket-policy --bucket "$BUCKET" --query Policy --output text > bucket-policy-before.json

# 3. Public read of the site content only.
aws s3api put-bucket-policy --bucket "$BUCKET" --policy "$(cat <<EOF
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "PublicReadSiteContent",
      "Effect": "Allow",
      "Principal": "*",
      "Action": "s3:GetObject",
      "Resource": [
        "arn:aws:s3:::$BUCKET/ui/*",
        "arn:aws:s3:::$BUCKET/landingpages/pages/*",
        "arn:aws:s3:::$BUCKET/landingpages/images/*",
        "arn:aws:s3:::$BUCKET/landingpages/templates/*"
      ]
    }
  ]
}
EOF
)"

# 4. No ACL-based public access.
aws s3api put-public-access-block --bucket "$BUCKET" \
  --public-access-block-configuration BlockPublicAcls=true,IgnorePublicAcls=true,BlockPublicPolicy=false,RestrictPublicBuckets=false

# 5. Check, from outside (no credentials):
base="https://$BUCKET.s3.$REGION.amazonaws.com"
curl -s -o /dev/null -w "list:   %{http_code} (want 403)\n" "$base/"
curl -s -o /dev/null -w "write:  %{http_code} (want 403)\n" -X PUT --data x "$base/landingpages/conf/probe.json"
curl -s -o /dev/null -w "ui:     %{http_code} (want 200)\n" "$base/ui/env-config.json"
# and one published page: "$base/landingpages/pages/<page id>.html" → 200
```

Rollback: `aws s3api put-bucket-policy --bucket "$BUCKET" --policy file://bucket-policy-before.json`.

Side effect: the legacy `ui/landingpage.html` builds a preview link that reads `landingpages/conf/<id>.json`
from the bucket; that preview stops working (the React app doesn't use it).

## Direct uploads: CORS and lifecycle

The browser PUTs uploads straight to the bucket with presigned URLs (docs/UPLOADS.md, "Direct uploads (S3)"),
so the bucket needs a CORS rule for the web app's origin and a lifecycle rule that expires staged files never
completed. `manage-infra.yml` sets both when it creates the bucket (the origin from the `APP_BASE_URL`
environment variable). For an existing bucket, once (credentials that may change the bucket):

```sh
BUCKET=<the S3_BUCKET value>
APP_ORIGIN=<the web app's origin, e.g. https://app.example.com — no trailing slash>

# Look first: both calls REPLACE the whole configuration; merge any rules printed here into the JSON below.
aws s3api get-bucket-cors --bucket "$BUCKET"                    # "NoSuchCORSConfiguration" = none
aws s3api get-bucket-lifecycle-configuration --bucket "$BUCKET" # "NoSuchLifecycleConfiguration" = none

aws s3api put-bucket-cors --bucket "$BUCKET" --cors-configuration '{
  "CORSRules": [{"AllowedOrigins": ["'"$APP_ORIGIN"'"], "AllowedMethods": ["PUT"],
                 "AllowedHeaders": ["content-type"], "ExposeHeaders": ["ETag"], "MaxAgeSeconds": 3000}]
}'
aws s3api put-bucket-lifecycle-configuration --bucket "$BUCKET" --lifecycle-configuration '{
  "Rules": [{"ID": "expire-upload-staging", "Filter": {"Prefix": "uploads/staging/"}, "Status": "Enabled",
             "Expiration": {"Days": 1}, "AbortIncompleteMultipartUpload": {"DaysAfterInitiation": 1}}]
}'

# Check the preflight a browser sends (want 200 with Access-Control-Allow-Origin: $APP_ORIGIN):
curl -s -o /dev/null -D - -X OPTIONS "https://$BUCKET.s3.amazonaws.com/uploads/staging/probe" \
  -H "Origin: $APP_ORIGIN" -H "Access-Control-Request-Method: PUT" -H "Access-Control-Request-Headers: content-type" | grep -i -E "^HTTP|access-control"
```

Only `PUT` from the app's origin is allowed, and only with a valid presigned URL (the bucket policy grants no
public write); public `GET` of the site prefixes is unchanged. Several origins (e.g. staging + production
sharing a bucket): list them all in `AllowedOrigins`.

## Still open

- **Pages behind a password** are kept under `landingpages/private/` (not public) and served by the app
  after the link's unlock (docs/LINK_PASSWORD.md, "Landing pages behind a password"). **Pages of expired,
  blocked or exhausted links without a password** stay readable at their bucket address by anyone who has
  it; page ids are random and can't be listed.
- **SVG uploads** are served from the bucket; a script inside one runs when the file is opened directly (on
  the bucket's origin, not the app's).
- Longer term: a fully private bucket behind CloudFront (origin access control).
