---
name: checks
description: "starcell の緑の定義。変更を検証済みと言う前と、最初の編集前に読む。go vet / go test / Linux クロスビルド / Docker 内での crun 統合テストの走らせ方と、避ける経路。"
---

# Checks

緑 = 以下が全て exit 0。CI サービスの表示は参考情報で、判定ではない。

リポジトリルートで:

    $ test -z "$(gofmt -l .)"
    $ go vet ./...
    $ go test ./...
    $ GOOS=linux GOARCH=amd64 go build ./...
    $ ./scripts/test-linux.sh
    $ docker build -t starcelld:check .
    $ (cd sdk/typescript && npm ci && npm run build)

実測: vet 0.3s、go test 1.3s（キャッシュ無し）、クロスビルド 0.5s、test-linux.sh 8.1s（イメージキャッシュあり。初回の build は apt と node の取得で数分）。

最後の 2 つは配布物。`Dockerfile` のイメージが `starcelld` の配布形で、`sdk/typescript` の `dist` が npm に公開する形。この 2 つだけはレジストリへのアクセスが必要で、オフラインでは走らない。

`scripts/test-linux.sh` が本物のバックエンド（overlay + crun）を通す唯一の経路。privileged な Linux コンテナの中で `go vet`、`go test`、SDK の統合テストを走らせる。ホストの `go test ./...` は build tag と skip で overlay と crun のテストが外れるので、これを欠かすとそこを一切検証しないまま通る。

overlay を使うテストは upperdir を置く場所を `STARCELL_TEST_ROOT` から受け取り、未設定なら skip する。`scripts/test-linux.sh` がボリュームのパスを渡す。他の経路で `go test ./...` を叩くとそのテストは黙って skip されるので、skip 数も読む。

`network=nat` のテストも同じ `STARCELL_TEST_ROOT` で分ける。このバックエンドは走ったホストのブリッジと iptables と sysctl を書き換えるので、捨てられるコンテナの中でしか走らせない。そのホスト状態は 1 つしかないため、`scripts/test-linux.sh` の `go test` は `-p 1` で走る。外すと `internal/network` と `internal/runner` が同時に nat バックエンドを開き、後から開いた方が相手の netns を回収して落ちる（6 回中 4 回で実測）。

`gofmt -l` は整形されていないファイルを並べても exit 0 を返すので、`test -z` で包む。包まない形は判定にならない。

`GOOS=linux` のビルドは Docker を立てずに `internal/layerfs/overlay_linux.go` と `internal/runner/crun_linux.go` を型検査する経路。macOS では build tag で外れるため、これを抜くと Linux 専用コードが壊れたまま通る。

## 前提

- Go 1.23 以上。

      $ go version

- Docker が起動していること。`test-linux.sh` は privileged コンテナと `starcell-test-state` ボリュームを使う。

      $ docker info --format '{{.ServerVersion}}'

- コンテナの中の Node、crun、`ip`、`iptables` はイメージが持つので、ホストには何も入れない。`sdk/typescript` の依存は TypeScript とその型定義だけで、実行時依存はないので `test-linux.sh` は npm install を要求しない。
- 状態をボリュームに置くのは、overlay の upperdir がコンテナの overlay2 上や tmpfs 上では使えないため。

## スコープ

絞らない。全体で 10 秒弱なので、変更ファイルの算出より全部走らせる方が速く、判定も単純になる。

## 避ける経路

- ホストで `cd sdk/typescript && node --test test/*.test.ts` を直接叩かない。macOS には crun と busybox が無く、`starcelld` も起動しない。`scripts/test-linux.sh` 経由だけ。
- `scripts/test-linux.sh` の中で TypeScript の型検査は走らない。型は `npm run build`（オンライン）と統合テストの実行時エラーが見ている。
- `--privileged` を外した構成は検証していない。overlay の mount と cgroup の書き込みに権限が必要。

## 落ちたとき

原因がこの skill の記述のずれなら、ここを直して1回だけ再実行する。コードの問題ならコードを直す。
走らせられなかったときは blocked と言い、緑とは言わない。
