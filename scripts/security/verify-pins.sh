#!/usr/bin/env bash
# 校验全仓 8 个生产 Dockerfile 的所有外部基础镜像是否钉到不可变 digest（@sha256:<64hex>）。
# 可选 --update 通过 docker buildx imagetools inspect 联网刷新 digest（需要 Docker + 网络）。
# 用法：
#   scripts/security/verify-pins.sh            # 只校验（CI/本地 fail-safe）
#   scripts/security/verify-pins.sh --update   # 联网更新 Dockerfile 中的 digest
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT"

MODE="check"
if [ "${1:-}" = "--update" ]; then
  MODE="update"
elif [ "${1:-}" = "-h" ] || [ "${1:-}" = "--help" ]; then
  sed -n '2,7p' "$0"
  exit 0
elif [ -n "${1:-}" ]; then
  echo "未知参数：$1" >&2
  sed -n '2,7p' "$0" >&2
  exit 2
fi

shopt -s nullglob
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
    echo "ERROR: 缺少 Dockerfile：$file" >&2
    exit 1
  fi
done

failed=0
for file in "${files[@]}"; do
  # 收集该 Dockerfile 内定义的 stage 名（FROM ... AS <stage>），用于跳过内部 stage 引用。
  stages="$(awk 'toupper($1)=="FROM" {for (i=1;i<=NF;i++) if (toupper($i)=="AS" && i<NF) print $(i+1)}' "$file")"

  lineno=0
  while IFS= read -r line || [ -n "$line" ]; do
    lineno=$((lineno + 1))
    # 仅处理 FROM 指令（忽略注释与空行）
    case "$line" in
      FROM\ *|FROM$'\t'*) ;;
      *) continue ;;
    esac
    ref="$(printf '%s\n' "$line" | awk '{print $2}')"
    # 跳过内部 stage 引用（如 FROM deps AS builder）
    is_stage=0
    if [ -n "$stages" ]; then
      while IFS= read -r st; do
        if [ "$ref" = "$st" ]; then is_stage=1; break; fi
      done <<< "$stages"
    fi
    if [ "$is_stage" -eq 1 ]; then continue; fi

    # 去掉已有 digest，得到 image:tag 或 image
    base="${ref%%@*}"
    if [ "$MODE" = "update" ]; then
      if ! command -v docker >/dev/null 2>&1; then
        echo "ERROR: --update 需要 docker（含 buildx）" >&2
        exit 127
      fi
      digest="$(docker buildx imagetools inspect "$base" 2>/dev/null | awk '/^Digest:/ && !found {print $2; found=1}')"
      if ! printf '%s' "$digest" | grep -Eq '^sha256:[0-9a-f]{64}$'; then
        echo "ERROR: 无法解析 $base 的 digest（网络或镜像名错误）" >&2
        exit 1
      fi
      new_ref="${base}@${digest}"
      python3 - "$file" "$lineno" "$new_ref" <<'PY'
import pathlib, sys
p = pathlib.Path(sys.argv[1])
lines = p.read_text(encoding="utf-8").splitlines(keepends=True)
idx = int(sys.argv[2]) - 1
parts = lines[idx].split()
parts[1] = sys.argv[3]
lines[idx] = " ".join(parts) + "\n"
p.write_text("".join(lines), encoding="utf-8")
PY
      echo "UPDATED $file:$lineno -> $new_ref"
    else
      if ! printf '%s' "$ref" | grep -Eq '@sha256:[0-9a-f]{64}$'; then
        echo "ERROR: $file:$lineno 基础镜像未钉 digest：$ref（应形如 image:tag@sha256:<64hex>）" >&2
        failed=1
      else
        echo "OK $file:$lineno $ref"
      fi
    fi
  done < "$file"
done

if [ "$failed" -ne 0 ]; then
  echo "基础镜像 digest 校验失败：请执行 scripts/security/verify-pins.sh --update 或手工钉 digest（见 docs/ops/security/supply-chain.md）" >&2
  exit 1
fi
if [ "$MODE" = "check" ]; then
  echo "所有 8 个生产 Dockerfile 基础镜像均已钉不可变 digest。"
fi
