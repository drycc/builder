#!/usr/bin/env bash
# Render gate for the platform TLS wiring in the Builder chart.
#
# The builder calls Passport's external hostname for service tokens. With the
# self-signed issuer it must trust the platform certificate; the ACME issuer is
# publicly trusted and needs no injection. The Passport URL is https in both
# modes.
set -euo pipefail

chart_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
workdir="$(mktemp -d)"
trap 'rm -rf "$workdir"' EXIT
cp -R "$chart_dir" "$workdir/builder"

helm dependency build "$workdir/builder" > /dev/null

render() {
  helm template test "$workdir/builder" \
    --set global.platformDomain=example.test "$@"
}

default_issuer_render="$(render)"
grep -q 'name: SSL_CERT_FILE' <<<"$default_issuer_render" \
  || { echo "the chart default must be the self-signed issuer with CA injection" >&2; exit 1; }

default_render="$(render --set global.certificateIssuer=selfSigned)"

grep -q 'value: https://drycc-passport.example.test' <<<"$default_render" \
  || { echo "DRYCC_PASSPORT_URL must be https in self-signed mode" >&2; exit 1; }
grep -q 'name: SSL_CERT_FILE' <<<"$default_render" \
  || { echo "missing SSL_CERT_FILE for the builder process" >&2; exit 1; }
grep -q 'value: /ca-bundle/drycc-ca.crt' <<<"$default_render" \
  || { echo "SSL_CERT_FILE must point at the merged bundle" >&2; exit 1; }
grep -q 'name: drycc-builder-ca-bundle' <<<"$default_render" \
  || { echo "missing the CA bundle init container" >&2; exit 1; }
grep -q 'secretName: drycc-tls' <<<"$default_render" \
  || { echo "missing the drycc-tls certificate secret volume" >&2; exit 1; }
grep -q 'cat /etc/ssl/certs/ca-certificates.crt /certs/tls.crt' <<<"$default_render" \
  || { echo "the CA init container must merge the system bundle with the platform certificate" >&2; exit 1; }

cronjob_render="$(helm template test "$workdir/builder" \
  --set global.platformDomain=example.test \
  --set global.certificateIssuer=selfSigned \
  --show-only templates/builder-cronjob-daily.yaml)"
grep -q 'name: SSL_CERT_FILE' <<<"$cronjob_render" \
  || { echo "the token-refresher CronJob must trust the platform certificate" >&2; exit 1; }
grep -q 'name: drycc-builder-ca-bundle' <<<"$cronjob_render" \
  || { echo "the token-refresher CronJob is missing the CA init container" >&2; exit 1; }
grep -q 'mountPath: /ca-bundle' <<<"$cronjob_render" \
  || { echo "the token-refresher CronJob is missing the CA mount" >&2; exit 1; }
grep -q 'secretName: drycc-tls' <<<"$cronjob_render" \
  || { echo "the token-refresher CronJob is missing the certificate volume" >&2; exit 1; }

acme_render="$(render --set global.certificateIssuer=acme)"

grep -q 'value: https://drycc-passport.example.test' <<<"$acme_render" \
  || { echo "DRYCC_PASSPORT_URL must be https in ACME mode" >&2; exit 1; }
if grep -q 'SSL_CERT_FILE' <<<"$acme_render"; then
  echo "ACME mode must not inject a CA bundle" >&2
  exit 1
fi
if grep -q 'secretName: drycc-tls' <<<"$acme_render"; then
  echo "ACME mode must not mount the platform certificate" >&2
  exit 1
fi

echo "builder passport TLS render gate passed"