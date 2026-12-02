# starcell

多数の AI エージェントに「1体につき1台の Linux 開発環境」を与えるためのランタイム。エージェント本体（LLM との対話、セッション状態）は環境の外で動き、シェルとファイル操作だけを環境に委譲する。

- Agent Runtime: ホスト側で動く。LLM の認証情報とセッションを持つ。環境が壊れても状態は残る。
- Environment Runtime (`starcelld`): Linux 環境の生成、コマンド実行、スナップショット、複製、破棄。AI については何も知らない。
- Sandbox: 環境ごとのプロセス隔離とリソース制限。crun（OCI ランタイム）を呼ぶ。

環境は「状態」であってプロセスではない。停止中の環境は常駐プロセスを持たず、ディスク上のメタデータとレイヤーだけで表される。コマンドを実行する間とファイル API を処理する間だけ、プロセスと overlay のマウントが生まれる。

## 構成

```
Agent Runtime (TypeScript)        sdk/typescript
  └─ createEnvironmentTools()     bash / read / write / edit / list
        │ Unix domain socket + JSON over HTTP
Environment Runtime (Go)          cmd/starcelld
  ├─ internal/env                 Environment / Snapshot のライフサイクル
  ├─ internal/layerfs             CoW ファイルシステム（overlay / copy）
  ├─ internal/network             コマンドが届く範囲（nat / host）
  ├─ internal/fsroot              環境の root から出られないファイル操作
  └─ internal/runner              プロセス実行（crun）
```

状態は 1 つのディレクトリに集約する。メタデータは環境ごとの `env.json` で、DB は使わない。

```
<root>/images/<name>/        読み取り専用の rootfs（全環境で共有）
<root>/environments/<id>/    env.json, upper/, work/, merged/
<root>/snapshots/<id>/       snapshot.json, diff/
<root>/run/                  crun の状態。起動時に前の daemon の置き残しを回収する
```

環境の lower は `images/<name>` から始まり、スナップショットから複製した環境では `snapshots/<id>/diff` が積み上がる。書き込みは upper にしか入らないので、同じ image から 100 環境作ってもベースは 1 つしか置かれない。

## バックエンド

| | 用途 |
|---|---|
| `layerfs=overlay` | 既定。OverlayFS で lower を共有する |
| `layerfs=copy` | lower を upper にコピーする。状態ディレクトリが overlay の upperdir になれないファイルシステム（tmpfs など）向け |
| `runner=crun` | 既定。OCI 設定を生成して `crun run`。pid/ipc/uts/mount/cgroup namespace、cgroups、capability 制限、seccomp |
| `network=nat` | 既定。コマンドごとに network namespace を作り、ブリッジ `starcell0` 経由で NAT する。`ip` と `iptables` を PATH に要求する |
| `network=host` | ホストの network namespace を共有する。ホストの loopback とポートを環境に渡す |

`starcelld` は Linux 専用で、`crun` を PATH に要求する。隔離しないバックエンドは持たない。

## 隔離の範囲

`GET /v1/info` の `isolation` が、その構成で実際に効いているものを返す。

- 環境の root はホストの root。user namespace は使っていないので、ホストの root と同じ uid で動く。device node を作られるとホストのディスクに届くため、`CAP_MKNOD` は渡していない。
- コマンドは自分の network namespace で走る。localhost はそのコマンドだけのもので、ホストのサービスには届かず、ポートを他の環境と争わない。外向きの通信はブリッジ経由で NAT する。ブリッジのポートは isolated なので、環境同士も互いに届かない。名前解決だけはホストの resolver に転送する（`/etc/resolv.conf` を bind で渡すので、環境の状態と snapshot には残らない）。
- seccomp は deny リスト。入れ子の user namespace（`clone`/`unshare` の `CLONE_NEWUSER`）と、capability では止まらないカーネル機能（`bpf`、`perf_event_open`、`userfaultfd`、`io_uring`、鍵管理、モジュール操作）を EPERM で落とす。
- ファイル API のパスは `openat2(RESOLVE_IN_ROOT)` で解決する。環境の中で作った `/etc/passwd` へのシンボリックリンクも、環境の中の `/etc/passwd` として解決される。
- exec の stdout と stderr は 1 MiB で打ち切り、`truncated` で知らせる。
- ファイル API が開くのは通常ファイルだけ。環境の中で作った FIFO や device を読もうとすると 400 で断る。64 MiB を超えるファイルは 413 で断り、それ以下は starcelld のメモリに溜めずにソケットへ流す。

信頼できないコードを環境の中で動かす前提なら、ホストの root を取られた時の影響範囲を別に用意すること（専用ホスト、VM）。

## 暴走した環境を止める

エージェントが終わらないコマンドを走らせても、環境は外から破棄できる。`DELETE /v1/environments/{id}` はその環境で走っているコマンドを中断してから片付けるので、コマンドの終了を待たない。書き込みでディスクを埋めるコマンドは、空きが `-disk-reserve` を割った時点で止める。

コマンドと環境には、リクエストが指定しなくても上限が付く。`starcelld` のフラグが既定値であり同時に上限でもある。

| | 既定 | |
|---|---|---|
| `-exec-timeout` | 5m | 1 コマンドの既定値と上限。リクエストの `timeoutMs` はこれより短くしかできない |
| `-transfer-timeout` | 5m | 1 ファイル転送の期限。読まなくなったクライアントが環境を持ち続けるのを防ぐ |
| `-network` | auto | `nat` はコマンドごとに network namespace。`host` はホストと共有する選択 |
| `-disk-reserve` | 2 GiB | 状態ファイルシステムに残す空き。切ったら書く操作は 507 で断る |
| `-memory-budget` | daemon の cgroup | 同時に走るコマンドが合計で約束できるメモリ。超える分は順番を待つ |
| `-max-commands` | 128 | 全環境を合わせて同時に走るコマンド数。超えた分は順番を待ち、自分の期限で諦める |
| メモリ | 2 GiB | `limits` が省略した分は環境ごとに埋める。cgroup はコマンドごと |
| CPU | shares 1024 / 200% | `cpuPercent` は 1 コア 100% の絶対上限（cgroup の quota） |
| プロセス数 | 512 | |

`limits` を省略した環境が上限なしになることはない。環境ごとに変えるなら作成時に `limits` を渡す。

同時実行の判定は数だけでなくメモリでも行う。コマンドは自分の `memoryBytes` を `-memory-budget` から予約してから起動し、足りなければ自分の期限まで待つ。既定の予算は daemon 自身の cgroup の上限（Nomad なら allocation のメモリ）で、なければマシンの総メモリ。`-max-commands` だけでは 128 コマンド × 2 GiB を許してしまい、allocation の OOM で starcelld ごと死ぬ。

## 入れる

サーバー（`starcelld`）は Linux 専用で、`crun` と、`network=nat` なら `ip` と `iptables` を PATH に要求する。コンテナイメージはそれらを同梱している。

```sh
# コンテナで動かす。crun の mount と cgroup の書き込みに特権が必要
docker run -d --privileged \
  -v starcell-state:/var/lib/starcell -v /run/starcell:/run/starcell \
  ghcr.io/licht-77/starcelld:latest -root /var/lib/starcell -socket /run/starcell/starcelld.sock

# ホストに置く。リリースの tar.gz（linux amd64 / arm64）か、Go から
go install github.com/LiCHT-77/starcell/cmd/starcelld@latest
sudo starcelld -root /var/lib/starcell -socket /run/starcell/starcelld.sock
```

クライアントは npm パッケージ。依存は無く、Node 20 以降で動く。

```sh
npm install @starcell/environment
```

`v*` タグを押すと、リリースの添付物、`ghcr.io/licht-77/starcelld`、npm の公開が `.github/workflows/release.yml` で揃う。npm は Trusted Publishing（OIDC）で公開するので、トークンは持たない。npmjs.com 側でこのリポジトリと `release.yml` を trusted publisher に登録しておくこと。

## 使う

image は rootfs のディレクトリ。環境は自分の `/bin/sh` を使うので、シェルと必要なライブラリが入っていること。OCI イメージから作る例:

```sh
mkdir -p /var/lib/starcell/images/ubuntu-dev
docker export "$(docker create ubuntu:24.04)" | tar -x -C /var/lib/starcell/images/ubuntu-dev
```

```ts
import { StarcellClient, createEnvironmentTools } from "@starcell/environment";

const client = new StarcellClient({ socketPath: "/run/starcell/starcelld.sock" });
const env = await client.create({
  image: "ubuntu-dev",
  limits: { memoryBytes: 2 * 1024 ** 3, cpuShares: 1024, cpuPercent: 400, maxPids: 256 },
});

await env.exec("apt-get install -y redis", { cwd: "/root", timeoutMs: 600_000 });
const fork = await env.fork();          // snapshot してから CoW で複製
const tools = createEnvironmentTools(env); // ハーネスに渡す
await env.destroy();
```

## API

ソケット上の JSON over HTTP。

| | |
|---|---|
| `GET /v1/info` | バックエンド、隔離の内容、image 一覧 |
| `POST /v1/environments` | `{image, limits}` |
| `GET /v1/environments`, `GET\|DELETE /v1/environments/{id}` | 一覧、取得、破棄 |
| `POST /v1/environments/{id}/exec` | `{argv, cwd, env, stdin, timeoutMs}` → `{exitCode, stdout, stderr, truncated}` |
| `POST /v1/environments/{id}/snapshots` | 書き込みレイヤーを捕捉 |
| `GET /v1/snapshots`, `DELETE /v1/snapshots/{id}` | 一覧、削除（複製元として使われている間は 409） |
| `POST /v1/snapshots/{id}/clone` | スナップショットから環境を生成 |
| `GET\|PUT\|DELETE /v1/environments/{id}/files?path=` | ファイル読み書き削除 |
| `GET /v1/environments/{id}/files/list?path=` | ディレクトリ一覧 |

## 検証

```sh
go test ./...            # Manager とパス解決。overlay と crun を使うテストは Linux でだけ走る
./scripts/test-linux.sh  # Docker 内で overlay + crun の実物に対して通す
./scripts/check-tla.sh   # spec/tla の不変条件を TLC で検査する
docker build .           # 配布するサーバーイメージ
(cd sdk/typescript && npm ci && npm run build)  # 配布する npm パッケージ
```

`spec/tla/Starcell.tla` は Manager の並行実行（環境ごとのガード、マウントの参照カウント、`env.json` と `snapshot.json` の参照関係）の TLA+ 仕様で、cfg 1 つが不変条件 1 つに対応する。ホストに java が無ければ `scripts/check-tla.sh` は TLC を Docker で走らせる。`tla2tools.jar` は同梱していないので、初回は script が出すコマンドで取得する。

`scripts/test-linux.sh` は `test/linux/Dockerfile` のイメージを建て、privileged コンテナの中で `go vet`、`go test`、SDK の統合テストを走らせる。overlay を使うテストは upperdir を置ける場所を `STARCELL_TEST_ROOT` から受け取り、未設定なら skip する。統合テストは busybox の rootfs を image にして `starcelld` を起動し、namespace、`maxPids` と CPU 上限の強制、環境から出られないファイル操作、タイムアウト、暴走したコマンドの中断を確認する。

## 現状の範囲

実装済みは、環境のライフサイクル、CoW によるスナップショットと複製、コマンド実行、ファイル API。

未実装: PTY、ポート公開のリバースプロキシ、egress プロキシ（行先の許可制）、user namespace、Btrfs サブボリューム、ディスククォータとディスク I/O 制限、Nomad のジョブ定義。

コマンドは終わるとプロセスも namespace も無くなるので、環境の中で立てたサーバはその exec の間しか生きていない。外から届かせるにはプロセスの永続化が先に必要。

ディスクは環境ごとに制限していない。代わりに全体の空きを見て、`-disk-reserve` を割ると書く操作を断り、走っているコマンドを止める。読み出しと破棄は断らない。環境ごとの上限には project quota が必要で、`<root>` のファイルシステムをそのつもりで用意する前提になるため入れていない。スナップショットの取得は upper のコピーで、reflink は使っていない（複製は CoW）。

network namespace は 1 コマンドあたりのコストを乗せる。`/bin/echo` の往復を 10 回平均で測ると `network=host` の 6.9ms に対して `network=nat` が 16.3ms（Docker Desktop / arm64）。

`overlay` と `crun` は Docker Desktop の Linux 5.15 / arm64（cgroups v2）で実測した。starcelld は自分の cgroup から子を委譲するので、特権コンテナの中に入れた構成も実測済み。root 不要で動かす場合（user namespace の UID/GID マッピング）と、Nomad のタスク内は未検証。ホストカーネルを共有するので、敵対的なコードに対する隔離強度は microVM と同等にはならない。
