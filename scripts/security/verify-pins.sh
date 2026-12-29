#!/usr/bin/env bash
# Verify that all production Dockerfiles pin external base images to immutable @sha256 digests.
# Usage:
#   scripts/security/verify-pins.sh            # Check only (default)
#   scripts/security/verify-pins.sh --update   # Refresh digests via docker buildx imagetools inspect
#   scripts/security/verify-pins.sh -h|--help  # Show help
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT"

MODE="check"
if [ "${1:-}" = "--update" ]; then
  MODE="update"
elif [ "${1:-}" = "-h" ] || [ "${1:-}" = "--help" ]; then
  sed -n '2,6p' "$0"
  exit 0
elif [ -n "${1:-}" ]; then
  echo "unknown option: $1" >&2
  sed -n '2,6p' "$0" >&2
  exit 2
fi

files=(
  deploy/docker/ai.Dockerfile
  deploy/docker/biz.Dockerfile
  deploy/docker/flink.Dockerfile
  deploy/docker/go.Dockerfile
  deploy/docker/web.Dockerfile
  scripts/backup/Dockerfile
  scripts/migrate/Dockerfile
  deploy/status-page/Dockerfile
)
for file in "${files[@]}"; do
  if [ ! -f "$file" ]; then
    echo "ERROR: missing Dockerfile: $file" >&2
    exit 1
  fi
done

failed=0
for file in "${files[@]}"; do
  stages="$(awk 'toupper($1)=="FROM" {for (i=1;i<=NF;i++) if (toupper($i)=="AS" && i<NF) print $(i+1)}' "$file")"

  lineno=0
  while IFS= read -r line || [ -n "$line" ]; do
    lineno=$((lineno + 1))
    case "$line" in
      FROM\ *|FROM$'\t'*) ;;
      *) continue ;;
    esac
    # Extract the image token after optional flags like --platform=...
    parsed="$(python3 -c '
import sys
parts = sys.argv[1].split()
for i, tok in enumerate(parts[1:], start=1):
    if not tok.startswith("--"):
        print(f"{i} {tok}")
        break
' "$line")"
    [ -n "$parsed" ] || continue
    tok_idx="${parsed%% *}"
    ref="${parsed#* }"

    is_stage=0
    if [ -n "$stages" ]; then
      while IFS= read -r st; do
        if [ "$ref" = "$st" ]; then is_stage=1; break; fi
      done <<< "$stages"
    fi
    if [ "$is_stage" -eq 1 ]; then continue; fi

    base="${ref%%@*}"
    if [ "$MODE" = "update" ]; then
      if ! command -v docker >/dev/null 2>&1; then
        echo "ERROR: --update requires docker with buildx" >&2
        exit 127
      fi
      digest="$(docker buildx imagetools inspect "$base" 2>/dev/null | awk '/^Digest:/ && !found {print $2; found=1}')"
      if ! printf '%s' "$digest" | grep -Eq '^sha256:[0-9a-f]{64}$'; then
        echo "ERROR: failed to resolve digest for $base" >&2
        exit 1
      fi
      new_ref="${base}@${digest}"
      python3 - "$file" "$lineno" "$tok_idx" "$new_ref" <<'PY'
import pathlib, sys
p = pathlib.Path(sys.argv[1])
lines = p.read_text(encoding="utf-8").splitlines(keepends=True)
idx = int(sys.argv[2]) - 1
tok = int(sys.argv[3])
parts = lines[idx].split()
parts[tok] = sys.argv[4]
lines[idx] = " ".join(parts) + "\n"
p.write_text("".join(lines), encoding="utf-8")
PY
      echo "UPDATED $file:$lineno -> $new_ref"
    else
      if ! printf '%s' "$ref" | grep -Eq '@sha256:[0-9a-f]{64}$'; then
        echo "ERROR: $file:$lineno unpinned base image: $ref" >&2
        failed=1
      else
        echo "OK $file:$lineno $ref"
      fi
    fi
  done < "$file"
done

if [ "$failed" -ne 0 ]; then
  echo "Image digest check failed; see docs/ops/security/supply-chain.md" >&2
  exit 1
fi
if [ "$MODE" = "check" ]; then
  echo "All 8 production Dockerfiles pin immutable digests."
fi
