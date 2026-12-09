#!/usr/bin/env bash
#
# PR 3 cutover — step 4. Deletes the old per-entity×per-action CRUD lambdas (and the old
# cors lambda), together with their API-Gateway routes and integrations, then redeploys
# the API so their former paths fall through to the $default proxy -> aws_api.
#
# These functions are no longer in the repo (collapsed into aws/api), so the deploy
# workflow can't target them — hence this one-off script. Idempotent and tolerant of
# already-deleted resources.
#
#   export AWS_REGION=...  AWS_API_ID=...  AWS_ACCOUNT_ID=...
#   ./scripts/cleanup-old-lambdas.sh
#
set -euo pipefail

: "${AWS_API_ID:?set AWS_API_ID}"
: "${AWS_REGION:?set AWS_REGION}"
: "${AWS_ACCOUNT_ID:?set AWS_ACCOUNT_ID}"

old=()
for e in customer campaign organization shorturl landingpage; do
  for a in create retrieve update delete list; do
    old+=("aws_${e}_${a}")
  done
done
old+=("aws_cors")

for fn in "${old[@]}"; do
  echo "== ${fn} =="
  arn="arn:aws:lambda:${AWS_REGION}:${AWS_ACCOUNT_ID}:function:${fn}"

  # Delete the API-Gateway routes + integrations that target this function.
  integ_ids=$(aws apigatewayv2 get-integrations --api-id "$AWS_API_ID" \
    --query "Items[?IntegrationUri=='${arn}'].IntegrationId" --output text 2>/dev/null || true)
  for iid in $integ_ids; do
    route_ids=$(aws apigatewayv2 get-routes --api-id "$AWS_API_ID" \
      --query "Items[?Target=='integrations/${iid}'].RouteId" --output text 2>/dev/null || true)
    for rid in $route_ids; do
      echo "  delete route ${rid}"
      aws apigatewayv2 delete-route --api-id "$AWS_API_ID" --route-id "$rid" || true
    done
    echo "  delete integration ${iid}"
    aws apigatewayv2 delete-integration --api-id "$AWS_API_ID" --integration-id "$iid" || true
  done

  echo "  delete function ${fn}"
  aws lambda delete-function --function-name "$fn" || true
done

echo "redeploying API..."
aws apigatewayv2 create-deployment --api-id "$AWS_API_ID" >/dev/null
echo "✅ cleanup complete — old CRUD paths now fall through to \$default -> aws_api"
