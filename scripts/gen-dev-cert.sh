#!/usr/bin/env bash
# Generate a local self-signed TLS certificate for APISIX development testing.
# Usage: scripts/gen-dev-cert.sh [-h|--help]
set -euo pipefail

if [ "${1:-}" = "-h" ] || [ "${1:-}" = "--help" ]; then
  sed -n '2,3p' "$0"
  exit 0
fi

CERT_DIR="$(cd "$(dirname "$0")/.." && pwd)/deploy/apisix/certs"
mkdir -p "$CERT_DIR"
cd "$CERT_DIR"

SUBJ="/CN=localhost"
case "$(uname -s)" in
  MINGW*|MSYS*|CYGWIN*) SUBJ="//CN=localhost" ;;
esac

openssl req -x509 -newkey rsa:2048 -nodes -days 365 \
  -keyout dev.key -out dev.crt \
  -subj "$SUBJ" \
  -addext "subjectAltName=DNS:localhost,IP:127.0.0.1"

echo "certs written: ${CERT_DIR}/dev.crt ${CERT_DIR}/dev.key"
