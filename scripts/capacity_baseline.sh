#!/usr/bin/env bash
# 容量基准一键复现(ROADMAP R4.4 / issue #57)。
# 用法:scripts/capacity_baseline.sh [10m_timeout]
# 输出:三档(100/1000/10000)实测表,直接粘贴进 docs/design/capacity-baseline.md。
set -euo pipefail
cd "$(dirname "$0")/.."

echo "环境:"
echo "  go:        $(go version)"
echo "  OS:        $(uname -sm) / $(uname -r)"
echo "  core 版本: $(git describe --tags --always 2>/dev/null || echo 'unknown')"
echo "  存储:      sqlite(glebarez,内存库,单写者替身)"
echo

GITFERRY_CAPACITY_BASELINE=1 go test ./service/ -run 'TestCapacityBaseline' -count=1 -v -timeout "${1:-30m}"
