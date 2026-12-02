#!/bin/sh
# Runs the suite against the real backends (overlay + crun) inside a Linux container.
set -eu
cd "$(dirname "$0")/.."

docker build -t starcell-test test/linux
docker volume create starcell-test-state >/dev/null
exec docker run --rm --privileged \
  -v "$PWD:/src" \
  -v starcell-test-state:/var/lib/starcell \
  -e STARCELL_TEST_ROOT=/var/lib/starcell \
  starcell-test sh -ec '
    rm -rf /var/lib/starcell/*
    # The checkout belongs to another uid on a CI runner, and go build stamps the
    # binary it makes for the integration tests with the VCS state.
    git config --global --add safe.directory /src
    go vet ./...
    go test -p 1 ./...
    cd sdk/typescript && node --test test/*.test.ts
  '
