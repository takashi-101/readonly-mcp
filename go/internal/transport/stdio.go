// Package transport は、MCP の要求を受け取る通信方式（stdio と HTTP）を受け持つ。
package transport

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"

	"github.com/takashi-101/readonly-mcp/go/internal/mcp"
)

// ServeStdio は標準入出力で、1行に1つの JSON-RPC メッセージをやり取りする。
// 入力が閉じられるか ctx が終わると戻る。
func ServeStdio(ctx context.Context, s *mcp.Server, in io.Reader, out io.Writer) error {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	w := bufio.NewWriter(out)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for sc.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		resp := s.Handle(line)
		if resp == nil {
			continue
		}
		if err := enc.Encode(resp); err != nil { // Encode は末尾に改行を付ける
			return err
		}
		if err := w.Flush(); err != nil {
			return err
		}
	}
	return sc.Err()
}
