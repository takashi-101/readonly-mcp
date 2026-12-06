# readonly-mcp

[![tests](https://github.com/takashi-101/readonly-mcp/actions/workflows/tests.yml/badge.svg)](https://github.com/takashi-101/readonly-mcp/actions/workflows/tests.yml)

MCPは共通規格であるがゆえに、1度突破されるとツールを跨いで被害が広がりやすい構造があります。そのため本実装では、参照専用（Read-Only）かつ対象スコープの限定によって破壊的操作を構造的に遮断しています。

## 概要（30秒で読めます）

指定したフォルダの文書だけを、AIが「一覧を見る」「語句で探す」「必要な行だけ読む」ことができるMCPサーバー（AIと外部の道具をつなぐ共通の仕組みの、道具側）です。

- 読み取り専用です。書き込み・削除・外部への通信の機能はありません。
- 読んだ記録（いつ・どの道具で・どのファイルの何行目か）を JSON Lines で残します。
- 同じ道具を、2つの実装で用意しています。

| 実装 | 通信方式 | 向いている使い方 |
|---|---|---|
| **Go 版**（`go/`） | stdio と HTTP（Streamable HTTP） | サーバーとして動かす。トークン認証・接続元の制限・構造化ログ・グレースフルシャットダウン・コンテナ（Cloud Run などの形）に対応 |
| Python 版（`readonly_mcp_server.py`） | stdio | Python の標準機能だけで動く。閉域の端末にファイルを運ぶだけで持ち込める |

## できること

| 道具 | 内容 |
|---|---|
| `list_documents` | 文書フォルダ内の .txt .md .csv の一覧と行数 |
| `search_documents` | 語句を含む行を、ファイル名・行番号付きで返す（50件まで） |
| `read_document` | 指定した行だけを行番号付きで返す（1回400行まで） |

文書フォルダの外のファイル、2MBを超えるファイル、上の3種類以外のファイルは読めません。

## Go 版（HTTP・コンテナ対応）

`go/` に、Python 版と同じ3つの道具・同じ制限・同じ記録形式を Go で書き直した版があります。Go の標準ライブラリだけで書いており、外部のパッケージは使っていません。1つの実行ファイルにまとまるので、Python の入っていない端末やコンテナにもそのまま置けます。

### Python 版から足したこと

| 項目 | 内容 |
|---|---|
| HTTP で待ち受け | MCP の Streamable HTTP（`POST /mcp` に JSON で答える）。通知には `202`、`GET` と `DELETE` には `405` を返す |
| 認証 | 環境変数 `READONLY_MCP_TOKEN` を入れると `Authorization: Bearer` を求める（比較は定数時間） |
| 接続元の制限 | `Origin` 付きの要求は `--allow-origin` で許可したものだけ通す（DNSリバインディング対策。MCP仕様の求め） |
| 入力の制限 | 本文1MBまで、`Content-Type: application/json` のみ、未対応の `MCP-Protocol-Version` は `400` |
| 運用 | `GET /healthz`、要求ごとの `X-Request-Id`、構造化ログ（JSON・`log/slog`）、読み書きのタイムアウト、停止合図（SIGTERM）で処理中の要求を待ってから終了 |
| 同時実行 | 複数の要求を同時に処理。記録ファイルへの書き込みは排他し、行が混ざらない |
| リンク対策 | シンボリックリンクの先が文書フォルダの外なら、読み取りも一覧も拒否 |
| コンテナ | `go/Dockerfile`（distroless・root 以外で実行）。環境変数 `PORT` があれば `0.0.0.0:$PORT` で待ち受ける（Cloud Run などの形） |

### 使い方

```
cd go
go build -o readonly-mcp ./cmd/readonly-mcp

# stdio（Claude Desktop などから起動）
./readonly-mcp --root ../docs

# HTTP（ローカルで確認）
READONLY_MCP_TOKEN=change-me ./readonly-mcp --root ../docs --http 127.0.0.1:8080
curl -s -H 'Authorization: Bearer change-me' -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_documents","arguments":{}}}' \
  http://127.0.0.1:8080/mcp

# コンテナ
docker build -t readonly-mcp ./go
docker run --rm -p 8080:8080 -e READONLY_MCP_TOKEN=change-me -v "$PWD/docs:/docs:ro" readonly-mcp
```

記録ファイルは、省略すると実行した場所の `logs/access_log.jsonl` に残ります。`--log -` で記録しません（コンテナでは構造化ログを使う想定）。

### 構成

```
go/
├── cmd/readonly-mcp/      起動・設定・グレースフルシャットダウン
└── internal/
    ├── docs/              文書フォルダの読み取り（外に出ない確認・一覧・検索・指定行）
    ├── mcp/               JSON-RPC 2.0 の振り分けと3つの道具、記録（JSON Lines）
    └── transport/         stdio と HTTP（認証・接続元の制限・ログ）
```

### 動作確認

```
cd go
go vet ./...
go test -race -cover ./...
```

テーブル駆動のテストで、フォルダ外・シンボリックリンク経由の拒否、2MB超・対象外の拡張子の拒否、行数の上限、JSON-RPC の誤りコード、HTTP の認証・接続元・本文の上限、同時に50件呼んだときの記録の整合を確かめます（`-race` でデータ競合も検出）。GitHub Actions では、あわせてコンテナを作って起動し、HTTP で道具を呼べること・トークンなしが `401` になること・停止合図で正常終了することを確かめています。

確認した環境（2026年12月）:

- Linux（Go 1.24）: 上のテストがすべて合格。カバレッジは `docs` 86.9%、`mcp` 83.6%、`transport` 95.4%
- 公式の MCP Python SDK（2.3.0）のクライアントから、stdio と HTTP（Streamable HTTP）の両方で接続し、初期化・道具の一覧・検索ができることを確認

## Python 版の動作確認

```
python test_client.py
```

9項目（初期化、道具の一覧、一覧・検索・指定行の読み取り、フォルダ外の拒否、書き込みの道具がないこと、ping、記録が残ること）を確かめます。

確認した環境（2026年10月）:

- Linux（Python 3.12）: 9/9。あわせて、公式のMCP Python SDK（2.3.0）のクライアントから接続し、初期化・道具の一覧・読み取りができることを確認
- Windows（Python 3.14）: 9/9

Windowsで `python` と打つと、Pythonではなく Microsoft Store の案内が開いて何も起きない場合があります。Windowsに最初から入っている仮の python.exe（アプリ実行エイリアス）が先に呼ばれるためです。そのときは、次のどちらかで動きます。

- Windowsの「設定」→「アプリ」→「アプリの詳細設定」→「アプリ実行エイリアス」で、「アプリ インストーラー python.exe」と「python3.exe」をオフにする
- `python` の代わりに、インストールしたPythonの場所をそのまま書いて実行する（例: `C:\Users\<ユーザー名>\AppData\Local\Python\bin\python.exe test_client.py`）

## Python 版を Claude Desktop（Windows）で使う

1. このフォルダを `C:\Users\<ユーザー名>\work\readonly-mcp` に置きます。
2. 読ませたい文書を `docs` フォルダに入れます。公開して問題のない文書だけにしてください。
3. `%APPDATA%\Claude\claude_desktop_config.json` に、`claude_desktop_config.example.json` の内容を書き足し、パスを自分の置き場所に合わせます。
4. Claude Desktop を再起動します。

設定例は `"command": "python"` で起動します。上の「動作確認」で `python` がそのまま動かなかった場合は、Claude Desktop からも起動しない可能性が高いです。アプリ実行エイリアスをオフにするか、`"command"` にPythonの場所をそのまま書いてください（JSONの中では `\` を `\\` と2つ重ねて書きます）。

## 記録の例

```
{"time_utc": "2026-10-20T23:47:02+00:00", "tool": "read_document", "path": "sample.md", "start_line": 6, "end_line": 7}
```

時刻は協定世界時（UTC）です。日本時間は9時間足してください。

## 限界

- PDFやWordは読めません。テキストに変換してから入れてください。
- 意味の近さで探す機能（ベクトル検索）はありません。語句の一致だけで探します。
- Python 版の通信方式は標準入出力（同じ端末の中でのやり取り）だけです。HTTP で使うときは Go 版を使います。
- Go 版の HTTP は、要求に JSON で答える形だけです。サーバーから通知を押し出す仕組み（SSE）とセッション管理は持ちません（読み取り専用で状態を持たないため）。

## 根拠（学習）

| 求められる力 | 機能 | 裏付けになる学習（発行元・名称・発行日） | 照会先 |
|---|---|---|---|
| 生成AI・LLMの実装（RAG・エージェント・MCP） | 標準入出力のJSON-RPCで、文書の一覧・検索・読み取りの3つの道具を公開するMCPサーバー（`readonly_mcp_server.py` の `handle`・`list_documents`・`search_documents`・`read_document`、`test_client.py`） | Anthropic「Introduction to Model Context Protocol」2026年4月9日 | https://verify.skilljar.com/c/f4mh7a6yywz4 |
| セキュリティ・ガバナンス | 参照専用・対象フォルダ限定のMCPサーバー（最小権限） | Amazon Web Services Training and Certification「AWS Knowledge: Security Champion - Training Badge」2025年11月10日 | https://www.credly.com/badges/ddab077d-58eb-4807-bec1-69e5c6aeb9a5 |

「求められる力」の分け方は、[プロフィール](https://github.com/takashi-101) の「FDE・AXで求められる力と、その根拠」と同じです。

## ライセンス

MIT
