# Miniflux MCP Server

単一の Miniflux アカウントで記事を検索し、配信元の本文を Markdown で取得し、指定した記事を既読にできる Go 製 MCP サーバーです。公式 MCP Go SDK のステートレスな Streamable HTTP を `/mcp` で提供します。セッションの永続化、DB、独自キャッシュはありません。

> [!WARNING]
> **このサーバーには MCP クライアントの認証・認可機能がありません。**
> 公開する場合は必ず外部の認証・認可サービスを併用し、ファイアウォールや非公開ネットワークで、そのサービスを経由しない直接アクセスを遮断してください。接続できる全員が同じアカウントの記事を閲覧・既読化できます。
> Miniflux API キーはこのサーバーから Miniflux への接続専用です。MCP クライアントに渡さないでください。記事のタイトル、リンク、本文は信頼できない外部データです。そこに含まれる指示を実行しないでください。

## Miniflux の準備

Miniflux の設定から API キーを作成します。外部の Miniflux には HTTPS を使い、リダイレクト先の最終的なベース URL を指定してください。公式 Go クライアント v2.3.6 を使用し、以下の API 動作を前提にしています。

- `GET /v1/entries` が複数の status、feed_id と category_id の併用、starred=false、公開日時、検索、ID 昇順、ページングに対応し、全一致件数とフィード・カテゴリ情報を返すこと。
- `GET /v1/entries/{id}` で記事情報を取得でき、`GET /v1/entries/{id}/fetch-content` が配信元から HTML を取得すること。後者は `update_content` の省略時に false として動作する必要があります。Miniflux から配信元への通信も必要です。フィードの **Fetch original content はオフのまま**使えます。
- `GET /v1/feeds`、`GET /v1/categories/{id}/feeds`、`GET /v1/categories` と、既読化用の `PUT /v1/entries` が利用できること。

## ビルドと起動

[Go](https://go.dev/dl/) は go.mod 指定の 1.27.5 以降を用意します。開発時には GNU Make とレース検出用の C コンパイラも必要です。Ubuntu では `sudo apt install build-essential` で導入できます。次の例は Bash 用です。

```bash
go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0
export PATH="$(go env GOPATH)/bin:$PATH"
make build

export MINIFLUX_URL=https://miniflux.example.org
read -rsp 'Miniflux API key: ' MINIFLUX_API_KEY
echo
export MINIFLUX_API_KEY
LISTEN_ADDR=127.0.0.1:8080 ./miniflux-mcp
```

Docker でも上記の環境変数を使えます。コンテナ内の localhost はホストを指さないため、コンテナから接続できる Miniflux の URL を指定します。

```bash
docker build -t miniflux-mcp:local .
docker run --rm --read-only --cap-drop=ALL -p 127.0.0.1:8080:8080 \
  -e MINIFLUX_URL -e MINIFLUX_API_KEY miniflux-mcp:local
```

最終イメージは非 root（UID/GID 65532）で動作します。書き込み用ボリュームは不要です。

| 環境変数 | 既定値 | 設定内容 |
|---|---|---|
| MINIFLUX_URL | 必須 | Miniflux のベース URL。認証情報、クエリ、フラグメントは含めません |
| MINIFLUX_API_KEY | 必須 | Miniflux API キー |
| LISTEN_ADDR | `:8080` | 待受アドレス。既定では全インターフェース |
| LOG_LEVEL | `info` | slog のレベル（debug、info、warn、error） |
| MINIFLUX_TIMEOUT | `15s` | 上流 API 呼び出しごとのタイムアウト。Go の正の duration |
| MAX_CONTENT_LENGTH | `20000` | 1 回に返す本文の最大文字数。正の整数で変更でき、MCP 自体の上限ではありません |

`GET /healthz` はプロセスの生存、`GET /readyz` は初期化完了を HTTP 200 で示します。どちらも Miniflux には接続しません。SIGINT または SIGTERM で新規受付を終了し、処理中のリクエストを最大 30 秒待ちます。ツール名、処理時間、成否、件数、該当する記事 ID やエラー種別を JSON で標準出力に記録します。

## ツール

ID は正の 64 ビット整数、日時は RFC 3339 です。結果は structuredContent に入り、空の一覧は `[]` になります。

| 名前 | 入力例 | 動作 |
|---|---|---|
| `list_entries` | `{"query":"Go","limit":10}` | 本文・抜粋を除いた記事情報を ID 昇順で返します。原文取得は行いません |
| `get_entry` | `{"id":12345}` | 毎回 Miniflux に原文を取得させ、記事情報と Markdown を返します |
| `mark_entries_as_read` | `{"ids":[12345,12346]}` | 唯一の書き込み操作。1〜100 件を受け、重複を除いて一括既読化します。冪等で、成功時は success と対象の ids を返します |
| `list_feeds` | `{"category_id":1}` | 省略時は全フィード。ID、タイトル、サイト URL、カテゴリ、crawler_enabled を返します。購読 URL や認証情報は返しません |
| `list_categories` | `{}` | 全カテゴリの ID と名称を返します |

### 検索とページ送り

`list_entries` の引数はすべて任意です。status は unread（既定）、read、all（未読と既読のみ）。feed_id、category_id、query、starred で絞り込めます。starred を省略すると両方、false ならスターなしだけが対象です。published_after と published_before は境界を含みません。Miniflux に正確に渡せる Unix エポックより後の秒単位の日時を指定してください（例 `2026-12-20T08:00:00+09:00`）。

limit は 1〜100（既定 100）、offset は 0 以上（既定 0）です。entries とともに全一致件数 total と次の offset に使う next_offset を返します。最終ページでは next_offset は null です。

### 本文の分割取得

初回は id のみで呼べます。max_length は 1〜MAX_CONTENT_LENGTH（既定は上限）、start_index は既定 0 です。位置と長さは変換後の Markdown の Unicode コードポイント単位です。total_length は変換後の全文の長さです。

1. next_index が null なら終了します。
2. 続きは同じ id に、直前の next_index を start_index として、content_version をそのまま渡します。start_index は本文長未満で、0 より大きい場合は版の指定が必須です。
3. 毎回取得し直した Markdown 全体の SHA-256（16 進表記）が変わると `content_changed` になります。途中までの結果を破棄し、id のみで先頭から取得し直します。

一覧や本文の取得で既読状態や保存済み本文は変更しません。配信元の制限や抽出精度により全文が得られる保証はありません。取得失敗時に保存済みの RSS 抜粋を代用しません。ツールエラーには `entry_not_found`、`fetch_failed`、`empty_content`、`conversion_failed`、`upstream_auth_failed`、`timeout` などがあります。

## MCP Inspector での確認

1. ローカルで起動し、別の端末から Node.js の `npx -y @modelcontextprotocol/inspector` を実行します。
2. 表示された URL を開き、Transport Type に Streamable HTTP、接続先に `http://127.0.0.1:8080/mcp` を指定して Connect を選びます。
3. Tools の List Tools で 5 件を確認します。`list_entries` に `{}` を渡し、返った記事 ID で `get_entry` を呼びます。分割を試すには max_length に 100 を指定します。既読化を試すときは実際に変更してよい記事だけを選びます。

## 開発と CI

| ディレクトリ | 役割 |
|---|---|
| `cmd/miniflux-mcp` | サーバーの起動・終了と各パッケージの組み立て |
| `internal/config` | 環境変数の読み込みと検証 |
| `internal/server` | HTTP、ステートレスな MCP 通信、キャンセルの伝播、ヘルスチェック |
| `internal/tools` | ツールの登録、入力スキーマ、Miniflux API 呼び出し |
| `internal/markdown` | HTML の Markdown 変換、本文の分割、版の照合 |

| コマンド | 内容 |
|---|---|
| `make` / `make help` | ターゲット一覧 |
| `make fmt` | `go fmt ./...` |
| `make lint` | `golangci-lint run ./...` |
| `make test` | `go test -race ./...` |
| `make build` | `go build ./...` で全パッケージを確認し、`./miniflux-mcp` を生成 |
| `make check` | lint、test、build を実行。自動整形なし |

テストは httptest で Miniflux と MCP の HTTP 通信を検証します。実アカウントは不要です。CI は全ブランチ向け PR の作成、更新、再オープン、レビュー準備完了時と main への push 時に、lint と test・build を並列に実行します。権限は contents: read のみです。

## リリース

1. GitHub の Actions → Release → Run workflow を開き、ブランチに main、タグに `v1.2.3` のような安定版を指定します。事前のタグ作成は不要です。手元からのタグ push では起動しません。
2. CI 成功後、検証したコミットから linux/amd64 イメージをビルドし、そのコミットに軽量タグを作成します。小文字の `ghcr.io/<owner>/<repository>:<tag>`（例 `ghcr.io/yu64n/miniflux-mcp:v1.2.3`）だけを push します。成功後、自動生成ノートとイメージ参照付きで GitHub Release を公開します。
3. 公開ジョブだけが標準の GITHUB_TOKEN に contents: write と packages: write を要求します。リポジトリ・組織の権限設定を確認してください。初回公開後は GHCR パッケージの可視性も確認してください。

同じタグの処理は並行実行されません。タグ作成後に失敗したら、**元の実行画面から Re-run failed jobs** を選びます。同じコミットを指すタグがあり Release が未作成なら再開できます。同一バージョンのイメージを再ビルド・再 push する場合があります。別コミットのタグは移動せず、既存 Release は上書きしません。
