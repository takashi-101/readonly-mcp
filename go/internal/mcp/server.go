// Package mcp は、MCP（Model Context Protocol）の JSON-RPC 2.0 の要求を受け取り、
// 読み取り専用の3つの道具を呼び出して応答を作る。通信方式（stdio / HTTP）には依存しない。
package mcp

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/takashi-101/readonly-mcp/go/internal/docs"
)

const (
	ServerName    = "readonly-docs"
	ServerVersion = "0.2.0"
)

// SupportedProtocolVersions は対応するMCPの版（新しい順）。
var SupportedProtocolVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

// JSON-RPC の誤りコード
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603
)

type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// IsNotification は id を持たない（返事をしない）メッセージかどうか。
func (r *Request) IsNotification() bool { return len(r.ID) == 0 }

type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func errorResponse(id json.RawMessage, code int, msg string) *Response {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return &Response{JSONRPC: "2.0", ID: id, Error: &RPCError{Code: code, Message: msg}}
}

var readOnly = map[string]bool{"readOnlyHint": true, "openWorldHint": false}

// Tools は公開する道具の定義（Python 版と同じ）。
var Tools = []map[string]any{
	{
		"name":        "list_documents",
		"description": "文書フォルダ内で読めるテキスト文書（.txt .md .csv）の一覧と行数を返す。",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
		"annotations": readOnly,
	},
	{
		"name":        "search_documents",
		"description": "文書フォルダ内の全文書から語句を探し、見つかったファイル名・行番号・その行を返す。",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{"type": "string", "description": "探す語句（大文字小文字は区別しない）"},
			},
			"required":             []string{"query"},
			"additionalProperties": false,
		},
		"annotations": readOnly,
	},
	{
		"name":        "read_document",
		"description": "指定した文書の指定した行だけを、行番号付きで返す。行を省略すると先頭から読む。",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":       map[string]any{"type": "string", "description": "list_documents が返したファイル名（文書フォルダからの相対パス）"},
				"start_line": map[string]any{"type": "integer", "minimum": 1, "description": "読み始める行（1から）"},
				"end_line":   map[string]any{"type": "integer", "minimum": 1, "description": "読み終える行（この行を含む）"},
			},
			"required":             []string{"path"},
			"additionalProperties": false,
		},
		"annotations": readOnly,
	},
}

// Server は道具の呼び出しと記録を受け持つ。複数の要求から同時に呼んでよい。
type Server struct {
	Store *docs.Store
	Log   *AccessLog // nil なら記録しない
}

// Handle は1つのメッセージ（JSONの1行分）を処理し、返事を返す。通知のときは nil を返す。
func (s *Server) Handle(raw []byte) *Response {
	var req Request
	if err := json.Unmarshal(raw, &req); err != nil {
		if trimmed := strings.TrimSpace(string(raw)); strings.HasPrefix(trimmed, "{") || trimmed == "" {
			return errorResponse(nil, CodeParseError, "JSONとして読めません。")
		}
		return errorResponse(nil, CodeInvalidRequest, "要求の形が正しくありません。")
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		if req.IsNotification() {
			return nil
		}
		return errorResponse(req.ID, CodeInvalidRequest, "要求の形が正しくありません。")
	}
	return s.dispatch(&req)
}

func (s *Server) dispatch(req *Request) (resp *Response) {
	defer func() { // 想定外の誤りでもサーバーは止めない
		if r := recover(); r != nil {
			if req.IsNotification() {
				resp = nil
				return
			}
			resp = errorResponse(req.ID, CodeInternalError, "サーバー内部の誤りです。")
		}
	}()

	ok := func(result any) *Response {
		if req.IsNotification() {
			return nil
		}
		return &Response{JSONRPC: "2.0", ID: req.ID, Result: result}
	}

	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		return ok(map[string]any{
			"protocolVersion": NegotiateVersion(p.ProtocolVersion),
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": ServerName, "version": ServerVersion},
			"instructions":    "読み取り専用です。文書の一覧・検索・指定行の読み取りだけができます。",
		})
	case "ping":
		return ok(map[string]any{})
	case "tools/list":
		return ok(map[string]any{"tools": Tools})
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return errorResponse(req.ID, CodeInvalidParams, "params の形が正しくありません。")
		}
		text, err := s.call(p.Name, p.Arguments)
		if err != nil {
			if docs.IsToolError(err) {
				s.Log.Write("error", map[string]any{"tool_name": p.Name, "message": err.Error()})
				return ok(toolResult(err.Error(), true))
			}
			if _, unknown := err.(unknownToolError); unknown {
				return errorResponse(req.ID, CodeInvalidParams, err.Error())
			}
			return errorResponse(req.ID, CodeInternalError, "サーバー内部の誤りです。")
		}
		return ok(toolResult(text, false))
	}
	if strings.HasPrefix(req.Method, "notifications/") || req.IsNotification() {
		return nil // 通知には返事をしない
	}
	return errorResponse(req.ID, CodeMethodNotFound, "対応していない要求です: "+req.Method)
}

// NegotiateVersion はクライアントが求めた版が対応一覧にあればその版を、無ければ最新版を返す。
func NegotiateVersion(requested string) string {
	for _, v := range SupportedProtocolVersions {
		if v == requested {
			return v
		}
	}
	return SupportedProtocolVersions[0]
}

func toolResult(text string, isError bool) map[string]any {
	return map[string]any{"content": []map[string]any{{"type": "text", "text": text}}, "isError": isError}
}

type unknownToolError string

func (e unknownToolError) Error() string { return "知らない道具です: " + string(e) }

func (s *Server) call(name string, rawArgs json.RawMessage) (string, error) {
	switch name {
	case "list_documents":
		list, err := s.Store.List()
		if err != nil {
			return "", err
		}
		s.Log.Write("list_documents", map[string]any{"count": len(list)})
		if len(list) == 0 {
			return "読める文書がありません。", nil
		}
		rows := make([]string, len(list))
		for i, d := range list {
			rows[i] = fmt.Sprintf("%s（%d行）", d.Path, d.Lines)
		}
		return strings.Join(rows, "\n"), nil

	case "search_documents":
		var a struct {
			Query *string `json:"query"`
		}
		if err := decodeArgs(rawArgs, &a); err != nil {
			return "", err
		}
		q := ""
		if a.Query != nil {
			q = *a.Query
		}
		hits, truncated, err := s.Store.Search(q)
		if err != nil {
			return "", err
		}
		logged := make([]map[string]any, len(hits))
		for i, h := range hits {
			logged[i] = map[string]any{"path": h.Path, "line": h.Line}
		}
		s.Log.Write("search_documents", map[string]any{"query": q, "hits": logged})
		if len(hits) == 0 {
			return fmt.Sprintf("「%s」は見つかりませんでした。", q), nil
		}
		out := make([]string, 0, len(hits)+1)
		for _, h := range hits {
			out = append(out, fmt.Sprintf("%s %d行目: %s", h.Path, h.Line, h.Text))
		}
		if truncated {
			out = append(out, fmt.Sprintf("（上限の%d件で打ち切りました）", docs.MaxSearchHits))
		}
		return strings.Join(out, "\n"), nil

	case "read_document":
		var a struct {
			Path      string `json:"path"`
			StartLine *int   `json:"start_line"`
			EndLine   *int   `json:"end_line"`
		}
		if err := decodeArgs(rawArgs, &a); err != nil {
			return "", err
		}
		start, end := 0, 0
		if a.StartLine != nil {
			if *a.StartLine < 1 {
				return "", &docs.ToolError{Msg: "start_line と end_line は 1 以上で、start_line ≦ end_line にしてください。"}
			}
			start = *a.StartLine
		}
		if a.EndLine != nil {
			if *a.EndLine < 1 {
				return "", &docs.ToolError{Msg: "start_line と end_line は 1 以上で、start_line ≦ end_line にしてください。"}
			}
			end = *a.EndLine
		}
		r, err := s.Store.Read(a.Path, start, end)
		if err != nil {
			return "", err
		}
		s.Log.Write("read_document", map[string]any{"path": a.Path, "start_line": r.Start, "end_line": r.End})
		if r.Total == 0 {
			return a.Path + " は空です。", nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%s（全%d行のうち %d〜%d行目）", r.Path, r.Total, r.Start, r.End)
		for i, ln := range r.Lines {
			fmt.Fprintf(&b, "\n%d: %s", r.Start+i, ln)
		}
		return b.String(), nil
	}
	return "", unknownToolError(name)
}

// decodeArgs は道具の引数を読む。型が違う場合は ToolError にする。
func decodeArgs(raw json.RawMessage, v any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return &docs.ToolError{Msg: "arguments の形が正しくありません。"}
	}
	return nil
}
