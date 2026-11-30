#!/bin/sh
# Runs the suite against the real backends (overlay + crun) inside a Linux container.
set -eu
cd "$(dirname "$0")/.."

docker build -t asterism-test test/linux
docker volume create asterism-test-state >/dev/null
exec docker run --rm --privileged \
  -v "$PWD:/src" \
  -v asterism-test-state:/var/lib/asterism \
  -e ASTERISM_TEST_ROOT=/var/lib/asterism \
  asterism-test sh -ec '
    rm -rf /var/lib/asterism/*
    go vet ./...
    go test ./...
    cd sdk/typescript && node --test test/*.test.ts
  '
