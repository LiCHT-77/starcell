---
name: checks
description: "asterism の緑の定義。変更を検証済みと言う前と、最初の編集前に読む。go vet / go test / Linux クロスビルド / sdk の統合テストの走らせ方と、避ける経路。"
---

# Checks

緑 = 以下が全て exit 0。CI サービスの表示は参考情報で、判定ではない。

リポジトリルートで:

    $ test -z "$(gofmt -l .)"
    $ go vet ./...
    $ go test ./...
    $ GOOS=linux GOARCH=amd64 go build ./...

`sdk/typescript` で:

    $ node --test test

全部で 3 秒以内（実測: vet 0.3s、go test 0.7s（キャッシュ無し）、クロスビルド 0.5s、node --test 1.2s）。

`gofmt -l` は整形されていないファイルを並べても exit 0 を返すので、`test -z` で包む。包まない形は判定にならない。

`GOOS=linux` のビルドは `internal/layerfs/overlay_linux.go` と `internal/runner/crun_linux.go` を型検査する唯一の経路。macOS では build tag で外れるため、これを抜くと Linux 専用コードが壊れたまま通る。

## 前提

- Go 1.23 以上と Node 22.6 以上。Node は型注釈の除去で `.ts` を直接実行するため、それ未満では `node --test test` が構文エラーになる。

      $ go version
      $ node -e 'const [a,b]=process.versions.node.split(".").map(Number); process.exit(a>22||(a===22&&b>=6)?0:1)'

- `node --test test` は内部で `go build -o <tmp>/asterismd ./cmd/asterismd` を実行し、`os.tmpdir()` に Unix socket を作る。Go が PATH に無い環境と、tmpdir が書けない環境では走らない。
- npm install は不要。`sdk/typescript` は依存を持たない。

## スコープ

絞らない。全体で 3 秒なので、変更ファイルの算出より全部走らせる方が速く、判定も単純になる。

## 避ける経路

- `npm test`（= `node --test test`）は使わない。同じ内容だが、`sdk/typescript` 以外から叩くと失敗するため、どこで走らせるかが曖昧になる。
- TypeScript の型検査は入れていない。`tsc` を入れるには npm install が必要で、オフラインでは走らない。型はエディタと `node --test` の実行時エラーまでしか見ていない。
- Linux 実機での `overlay` と `crun` の動作確認は、このコマンド列に含まれない。クロスビルドが通っても実行できたことにはならない。

## 落ちたとき

原因がこの skill の記述のずれなら、ここを直して1回だけ再実行する。コードの問題ならコードを直す。
走らせられなかったときは blocked と言い、緑とは言わない。
