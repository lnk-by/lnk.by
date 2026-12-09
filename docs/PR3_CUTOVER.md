# PR 3 cutover — collapsing the CRUD lambdas into one API lambda

PR 3 replaced the ~26 per-entity×per-action CRUD lambdas with a single **`aws_api`**
lambda that runs the shared router (`shared/httpapi`) behind an API-Gateway `$default`
proxy route. The repo no longer builds or deploys the old functions — but your deployed
AWS account still has them until this cutover is done.

This is **infra work** (API Gateway + Lambda) outside the Go repo. Do it in this order;
the cutover is only complete after **step 4**.

## Prerequisites

AWS credentials with Lambda + API-Gateway permissions, and these set in your environment
(the same vars the deploy workflow uses):

```sh
export AWS_REGION=...          # e.g. eu-central-1
export AWS_API_ID=...          # the HTTP API id
export AWS_ACCOUNT_ID=...
export AWS_USER_POOL_ID=...    # Cognito user pool (for JWKS/issuer)
```

## Step 1 — deploy the API lambda

Use the **🗄️ Manage Application** workflow (`deploy-matrix.yml`) with **`deploy_api = true`,
operation = Deploy**. On a first create it will:

- build & zip `aws/api`,
- create the `aws_api` function (256 MB),
- set its env: `AUTH_MODE=jwt`, `JWT_JWKS_URL`, `JWT_ISSUER` (Cognito). `JWT_AUDIENCE` is
  intentionally left unset — Cognito **access** tokens carry no `aud`, so the router
  validates issuer + signature + expiry only,
- create the `$default` proxy route → `aws_api` with **no** authorizer. The router does
  per-route auth itself (there are public endpoints: `POST /shorturls`, the invite
  describe/accept, `/go`), so a gateway authorizer on `$default` would wrongly 401 them.

> **Updating an existing `aws_api`:** the workflow only sets env on *create*. If the
> function already exists, set the env yourself:
> ```sh
> aws lambda update-function-configuration --function-name aws_api \
>   --environment "Variables={DB_URL=...,DB_USER=...,DB_PASSWORD=...,S3_BUCKET=...,AUTH_MODE=jwt,\
> JWT_JWKS_URL=https://cognito-idp.$AWS_REGION.amazonaws.com/$AWS_USER_POOL_ID/.well-known/jwks.json,\
> JWT_ISSUER=https://cognito-idp.$AWS_REGION.amazonaws.com/$AWS_USER_POOL_ID}"
> ```

## Step 2 — verify (before deleting anything)

With `aws_api` deployed and `$default` routed, the **new** paths already work (they have no
old specific route), and unmatched paths fall through to `aws_api`:

```sh
BASE="https://$AWS_API_ID.execute-api.$AWS_REGION.amazonaws.com"   # or your custom domain
# public — no auth
curl -si -X POST "$BASE/shorturls" -d '{"target":"https://example.com"}' | head -1
# authed — Cognito access token + active org
curl -si "$BASE/campaigns" -H "Authorization: Bearer $TOKEN" -H "X-Org-Id: $ORG" | head -1
# a PR2 path that only exists on the new lambda
curl -si "$BASE/invitations/sometoken" | head -1
```

Note the **old specific routes still shadow their paths** (API Gateway prefers a specific
route over `$default`), so `GET /campaigns` may still hit the old, now-frozen lambda until
step 4. That split-brain is why the cutover isn't finished yet.

## Step 3 — the redirect stays separate

`/go` must keep routing to the **`aws_redirect`** lambda (hot path, async stats, 301). Leave
that route as-is; don't let `$default` swallow it (a specific `GET /go/{id}` route wins over
`$default`, so this is automatic as long as the redirect route exists).

## Step 4 — delete the old functions and routes (completes the cutover)

Run the cleanup script. It deletes the 26 old functions (`aws_<entity>_<action>` + `aws_cors`)
and their API-Gateway routes/integrations, then redeploys the API so **all** their former
paths fall through to `$default` → `aws_api`:

```sh
./scripts/cleanup-old-lambdas.sh
```

Then re-run the step-2 checks — now `GET /campaigns`, `GET /customers`, etc. are served by
`aws_api`.

## CORS

The router handles `OPTIONS`/CORS itself (`corsMiddleware`), and `$default` catches
`OPTIONS`, so the old `aws_cors` lambda + per-route CORS setup are gone (deleted in step 4).

## Rollback

The old per-route code is in git before PR 3 (parent of the PR-3 merge). If needed you can
check it out and redeploy, but prefer fixing forward — the shared router is the single
source of truth now.
