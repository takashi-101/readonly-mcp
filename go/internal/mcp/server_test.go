package mcp

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/takashi-101/readonly-mcp/go/internal/docs"
)

func newServer(t *testing.T) (*Server, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "sample.md"), []byte("# 見出し\n本文\n記録が残るか\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := docs.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(t.TempDir(), "logs", "access.jsonl")
	alog, err := OpenAccessLog(logPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { alog.Close() })
	return &Server{Store: store, Log: alog}, logPath
}

// call は要求を送り、応答を map で返す。
func call(t *testing.T, s *Server, req string) map[string]any {
	t.Helper()
	resp := s.Handle([]byte(req))
	if resp == nil {
		return nil
	}
	b, _ := json.Marshal(resp)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func toolText(m map[string]any) (string, bool) {
	r := m["result"].(map[string]any)
	return r["content"].([]any)[0].(map[string]any)["text"].(string), r["isError"].(bool)
}

func TestInitializeVersion(t *testing.T) {
	s, _ := newServer(t)
	for req, want := range map[string]string{"2025-03-26": "2025-03-26", "1999-01-01": "2025-06-18"} {
		m := call(t, s, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+req+`"}}`)
		if got := m["result"].(map[string]any)["protocolVersion"]; got != want {
			t.Errorf("要求 %s → %v, want %s", req, got, want)
		}
	}
}

func TestToolsListOnlyReadOnly(t *testing.T) {
	s, _ := newServer(t)
	m := call(t, s, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	tools := m["result"].(map[string]any)["tools"].([]any)
	var names []string
	for _, x := range tools {
		tool := x.(map[string]any)
		names = append(names, tool["name"].(string))
		if tool["annotations"].(map[string]any)["readOnlyHint"] != true {
			t.Errorf("%s に readOnlyHint がない", tool["name"])
		}
	}
	if strings.Join(names, ",") != "list_documents,search_documents,read_document" {
		t.Fatalf("道具 = %v", names)
	}
}

func TestToolCalls(t *testing.T) {
	s, logPath := newServer(t)
	text, isErr := toolText(call(t, s, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_documents","arguments":{}}}`))
	if isErr || text != "sample.md（3行）" {
		t.Errorf("list_documents = %q", text)
	}
	text, _ = toolText(call(t, s, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"search_documents","arguments":{"query":"記録"}}}`))
	if text != "sample.md 3行目: 記録が残るか" {
		t.Errorf("search_documents = %q", text)
	}
	text, _ = toolText(call(t, s, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"read_document","arguments":{"path":"sample.md","start_line":2,"end_line":3}}}`))
	if text != "sample.md（全3行のうち 2〜3行目）\n2: 本文\n3: 記録が残るか" {
		t.Errorf("read_document = %q", text)
	}
	text, isErr = toolText(call(t, s, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"read_document","arguments":{"path":"../../etc/passwd"}}}`))
	if !isErr || !strings.Contains(text, "外") {
		t.Errorf("外のファイル: isError=%v text=%q", isErr, text)
	}
	text, isErr = toolText(call(t, s, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"read_document","arguments":{"path":"sample.md","start_line":0}}}`))
	if !isErr {
		t.Errorf("start_line=0 は誤りになるべき: %q", text)
	}
	text, isErr = toolText(call(t, s, `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"read_document","arguments":{"path":1}}}`))
	if !isErr {
		t.Errorf("型違いの引数は誤りになるべき: %q", text)
	}

	// 記録が JSON Lines で残っていること
	f, err := os.Open(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var found bool
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e map[string]any
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatalf("記録の行が JSON でない: %s", sc.Text())
		}
		if e["tool"] == "read_document" && e["start_line"] == float64(2) && e["end_line"] == float64(3) {
			found = true
		}
	}
	if !found {
		t.Error("read_document の行範囲が記録されていない")
	}
}

func TestProtocolErrors(t *testing.T) {
	s, _ := newServer(t)
	cases := map[string]float64{
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"write_document","arguments":{}}}`: CodeInvalidParams,
		`{"jsonrpc":"2.0","id":10,"method":"resources/list"}`:                                              CodeMethodNotFound,
		`{broken`: CodeParseError,
		`[1,2]`:   CodeInvalidRequest,
		`{"jsonrpc":"1.0","id":11,"method":"ping"}`: CodeInvalidRequest,
	}
	for req, code := range cases {
		m := call(t, s, req)
		if m == nil || m["error"] == nil || m["error"].(map[string]any)["code"] != code {
			t.Errorf("%s → %v, want code %v", req, m, code)
		}
	}
	if m := call(t, s, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); m != nil {
		t.Errorf("通知には返事をしない: %v", m)
	}
	if m := call(t, s, `{"jsonrpc":"2.0","id":12,"method":"ping"}`); len(m["result"].(map[string]any)) != 0 {
		t.Errorf("ping = %v", m)
	}
}

// 同時に呼んでも記録の行が混ざらないこと（go test -race で確かめる）
func TestConcurrentCalls(t *testing.T) {
	s, logPath := newServer(t)
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			call(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_documents","arguments":{"query":"本文"}}}`)
		}()
	}
	wg.Wait()
	b, _ := os.ReadFile(logPath)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 50 {
		t.Fatalf("記録の行数 = %d, want 50", len(lines))
	}
	for _, l := range lines {
		if !json.Valid([]byte(l)) {
			t.Fatalf("壊れた行: %s", l)
		}
	}
}
