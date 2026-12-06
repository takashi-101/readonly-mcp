// readonly-mcp は、指定したフォルダの文書だけを AI が「一覧を見る」「語句で探す」
// 「必要な行だけ読む」ことができる、読み取り専用の MCP サーバー（Go 版）。
//
// 使い方:
//
//	readonly-mcp --root <文書フォルダ> [--log <記録ファイル>]               # stdio（Claude Desktop など）
//	readonly-mcp --root <文書フォルダ> --http 127.0.0.1:8080              # HTTP（POST /mcp）
//
// 環境変数 PORT があれば HTTP で 0.0.0.0:$PORT に待ち受ける（Cloud Run などのコンテナ実行向け）。
// 環境変数 READONLY_MCP_TOKEN があれば、HTTP では Authorization: Bearer <トークン> を求める。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/takashi-101/readonly-mcp/go/internal/docs"
	"github.com/takashi-101/readonly-mcp/go/internal/mcp"
	"github.com/takashi-101/readonly-mcp/go/internal/transport"
)

type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "[readonly-mcp]", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		root    = flag.String("root", "", "読ませる文書フォルダ（必須）")
		logPath = flag.String("log", "", "記録ファイル（省略時は ./logs/access_log.jsonl。\"-\" で記録しない）")
		addr    = flag.String("http", "", "HTTP で待ち受けるアドレス（例 127.0.0.1:8080）。省略時は stdio")
		origins listFlag
	)
	flag.Var(&origins, "allow-origin", "HTTP で受け付けるブラウザの接続元（複数指定可）")
	flag.Parse()

	if *root == "" {
		flag.Usage()
		return errors.New("--root を指定してください")
	}
	store, err := docs.Open(*root)
	if err != nil {
		return err
	}

	var alog *mcp.AccessLog
	if *logPath != "-" {
		p := *logPath
		if p == "" {
			p = filepath.Join("logs", "access_log.jsonl")
		}
		if alog, err = mcp.OpenAccessLog(p); err != nil {
			return fmt.Errorf("記録ファイルを開けません: %w", err)
		}
		defer alog.Close()
	}
	srv := &mcp.Server{Store: store, Log: alog}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if port := os.Getenv("PORT"); port != "" && *addr == "" {
		*addr = "0.0.0.0:" + port
	}
	if *addr == "" {
		// stdio では標準出力を通信に使うので、ログは標準エラーにも出さない。
		return transport.ServeStdio(ctx, srv, os.Stdin, os.Stdout)
	}
	return serveHTTP(ctx, srv, *addr, origins)
}

func serveHTTP(ctx context.Context, srv *mcp.Server, addr string, origins []string) error {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	token := os.Getenv("READONLY_MCP_TOKEN")
	if token == "" && !strings.HasPrefix(addr, "127.0.0.1:") && !strings.HasPrefix(addr, "localhost:") {
		logger.Warn("READONLY_MCP_TOKEN が未設定のまま、ローカル以外で待ち受けています", "addr", addr)
	}
	hs := &http.Server{
		Addr: addr,
		Handler: transport.NewHTTPHandler(srv, transport.HTTPConfig{
			Token: token, AllowedOrigins: origins, Logger: logger,
		}),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		logger.Info("listening", "addr", addr, "root", srv.Store.Root(), "auth", token != "")
		errCh <- hs.ListenAndServe()
	}()
	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}
	// 止める合図を受けたら、処理中の要求を待ってから終える（グレースフルシャットダウン）。
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	logger.Info("shutting down")
	return hs.Shutdown(shutdownCtx)
}
