#!/usr/bin/env bash
# TLC で spec/tla の不変条件を検査する。cfg 1 つが不変条件 1 つに対応する。
# 引数に cfg 名（拡張子なし）を渡すとそれだけを見る。
set -euo pipefail

cd "$(dirname "$0")/.."
spec="$PWD/spec/tla"
jar=${TLA_TOOLS_JAR:-$spec/tla2tools.jar}

if [ ! -f "$jar" ]; then
	echo "tla2tools.jar がない: $jar" >&2
	echo "  curl -sSL -o \"$jar\" https://github.com/tlaplus/tlaplus/releases/latest/download/tla2tools.jar" >&2
	exit 1
fi

tlc() {
	if java -version >/dev/null 2>&1; then
		(cd "$spec" && java -cp "$jar" tlc2.TLC "$@")
	else
		docker run --rm -v "$spec:/w" -v "$jar:/tla2tools.jar" -w /w \
			eclipse-temurin:21-jre java -XX:UseSVE=0 -cp /tla2tools.jar tlc2.TLC "$@"
	fi
}

names=("$@")
if [ ${#names[@]} -eq 0 ]; then
	names=()
	for c in "$spec"/*.cfg; do names+=("$(basename "$c" .cfg)"); done
fi

status=0
for name in "${names[@]}"; do
	echo "== $name"
	if out=$(tlc -config "$name.cfg" -deadlock -workers auto Starcell 2>&1); then
		echo "$out" | grep -E 'states generated|No error has been found' | tail -2
	else
		status=1
		echo "$out" | grep -E '^Error: Invariant'
		echo "$out" | sed -nE 's/^State ([0-9]+): <([A-Za-z]+) .*/  \1. \2/p'
		echo "  最終状態:"
		echo "$out" | awk '/^State [0-9]+: </{buf=""; next} /^\/\\/{buf=buf"    "$0"\n"} END{printf "%s", buf}'
	fi
done
exit $status
