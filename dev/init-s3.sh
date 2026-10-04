#!/bin/bash
# LocalStack ready-hook: create the SPA bucket and upload the sample app.
set -e
export AWS_ACCESS_KEY_ID=test
export AWS_SECRET_ACCESS_KEY=test
export AWS_DEFAULT_REGION=us-east-1

if command -v awslocal >/dev/null 2>&1; then
  AWS_CMD="awslocal"
else
  AWS_CMD="aws --endpoint-url=http://localhost:4566"
fi

$AWS_CMD s3 mb s3://spa-assets 2>/dev/null || true
$AWS_CMD s3 sync /sample-spa s3://spa-assets --delete

echo "SPA assets uploaded to s3://spa-assets"