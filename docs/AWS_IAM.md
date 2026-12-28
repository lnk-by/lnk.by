# AWS: one IAM role per lambda

Each lambda runs under its own role, `<function>_role` (for example `aws_api_role`), holding only
what that lambda calls. The deploy workflow (`.github/workflows/deploy-one-lambda.yml`, step
"Config Lambda Role") creates or updates the role on every deploy, so a change to the table below, or
to an archive variable, reaches the role on the next deploy. Removing a lambda removes its role.
This replaces the former shared, hand-made `LAMBDA_MANAGER` role, which had collected every grant.

| Role | Beyond logs + VPC networking (`AWSLambdaVPCAccessExecutionRole`) |
|---|---|
| `aws_redirect_role` | `lambda:InvokeFunction` on `aws_stats_record` (records each click) |
| `aws_api_role` | the page store on `S3_BUCKET`: `ListBucket`, `Get/Put/DeleteObject` — which also covers direct uploads (presigning a PUT to `uploads/staging/` needs `PutObject`; reading the staged file `GetObject`, its size via `HeadObject` likewise; deleting it `DeleteObject`, docs/UPLOADS.md); `GetObject` on the `AUDIT_ARCHIVE` prefix (archived audit downloads) |
| `aws_preview_refresh_role` | the page store on `S3_BUCKET`: `ListBucket`, `Get/Put/DeleteObject` (also deletes expired staged uploads) |
| `aws_template_list_role`, `aws_template_retrieve_role` | `ListBucket`, `GetObject` on `S3_BUCKET` |
| `aws_stats_retention_role` | `Get/PutObject` on the `CLICK_ARCHIVE` prefix |
| `aws_audit_job_role` | `Get/PutObject` on the `AUDIT_ARCHIVE` prefix |
| `aws_stats_record_role`, `aws_notify_drain_role`, `aws_user_created_role` | nothing |

The API and preview-refresh lambdas set up their S3 client at start (`s3client.InitializeFromEnvironment`), as
the template lambdas do: the page store defaults to S3.

The grants are the inline policy `access`; a role with nothing beyond the basics has none. The deploy
log prints each role's grants (no secrets).

## What the deploy credentials need

The GitHub deploy user (`AWS_ACCESS_KEY_ID`) now manages roles, so besides what it had it needs, on
`arn:aws:iam::<account>:role/aws_*_role`:

```
iam:GetRole  iam:CreateRole  iam:DeleteRole  iam:UpdateAssumeRolePolicy
iam:AttachRolePolicy  iam:DetachRolePolicy  iam:PutRolePolicy  iam:DeleteRolePolicy
iam:PassRole        (to give the role to the lambda)
```

## Moving existing lambdas

1. Grant the deploy user the permissions above.
2. Deploy each lambda once (Manage Application). A lambda found under another role is moved to its own
   (`update-function-configuration --role`); a new role takes a few seconds before Lambda accepts it,
   and the deploy retries meanwhile.
3. When every lambda runs under its own role (Lambda console, Configuration → Permissions), delete
   `LAMBDA_MANAGER` by hand. The workflow never touches it.
