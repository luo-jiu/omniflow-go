#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
export GOCACHE="${GOCACHE:-/tmp/go-build}"

# 常规检查不继承本机启用外部数据源测试的开关。需要联调时单独运行对应的 go test。
for name in "${!OMNIFLOW_@}"; do
  case "$name" in
    OMNIFLOW_TEST_*|OMNIFLOW_*_TEST|OMNIFLOW_*_TEST_*|OMNIFLOW_DISPOSABLE_*) unset "$name" ;;
  esac
done

unformatted="$(gofmt -l cmd internal tools)"
if [[ -n "$unformatted" ]]; then
  printf 'Run gofmt on:\n%s\n' "$unformatted" >&2
  exit 1
fi

go run -mod=readonly github.com/google/wire/cmd/wire diff ./internal/bootstrap
go vet ./...
go test ./...
go build -o ./bin/of ./cmd/cli
./bin/of --help >/dev/null
