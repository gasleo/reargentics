#!/usr/bin/env bash
# Compila cada cmd/<nombre> en bin/<nombre>.exe
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p bin
for d in cmd/*/; do
  n=$(basename "$d")
  go build -trimpath -ldflags "-s -w" -o "bin/$n.exe" "./cmd/$n"
done
