package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/takashi-101/readonly-mcp/go/internal/docs"
	"github.com/takashi-101/readonly-mcp/go/internal/mcp"
)

func newMCP(t *testing.T) *mcp.Server {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "sample.md"), []byte("本文\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := docs.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	return &mcp.Server{Store: store}
}

func TestStdio(t *testing.T) {
	in := strings.NewReader(strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		``,
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`,
	}, "\n"))
	var out bytes.Buffer
	if err := ServeStdio(context.Background(), newMCP(t), in, &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("応答は2行のはず（通知と空行には返事をしない）: %q", out.String())
	}
	if !strings.Contains(lines[0], `"protocolVersion":"2025-06-18"`) || !strings.Contains(lines[1], `"id":2`) {
		t.Fatalf("応答 = %q", lines)
	}
}

func post(h http.Handler, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHTTP(t *testing.T) {
	h := NewHTTPHandler(newMCP(t), HTTPConfig{Token: "s3cret", AllowedOrigins: []string{"https://ok.example"}})
	auth := map[string]string{"Authorization": "Bearer s3cret"}

	rec := post(h, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_document","arguments":{"path":"sample.md"}}}`, auth)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("code=%d ct=%s", rec.Code, rec.Header().Get("Content-Type"))
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rec.Body.String(), "1: 本文") {
		t.Errorf("本文が返らない: %s", rec.Body.String())
	}
	if rec.Header().Get("X-Request-Id") == "" {
		t.Error("X-Request-Id が付いていない")
	}

	cases := []struct {
		name string
		body string
		hdr  map[string]string
		want int
	}{
		{"トークンなし", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, nil, http.StatusUnauthorized},
		{"トークン違い", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, map[string]string{"Authorization": "Bearer x"}, http.StatusUnauthorized},
		{"許可外の接続元", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, map[string]string{"Authorization": "Bearer s3cret", "Origin": "https://evil.example"}, http.StatusForbidden},
		{"許可した接続元", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, map[string]string{"Authorization": "Bearer s3cret", "Origin": "https://ok.example"}, http.StatusOK},
		{"通知は202", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, auth, http.StatusAccepted},
		{"未対応の版", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, map[string]string{"Authorization": "Bearer s3cret", "MCP-Protocol-Version": "1999-01-01"}, http.StatusBadRequest},
		{"本文が大きすぎる", `{"x":"` + strings.Repeat("a", maxBodyBytes) + `"}`, auth, http.StatusRequestEntityTooLarge},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if rec := post(h, c.body, c.hdr); rec.Code != c.want {
				t.Fatalf("code = %d, want %d (%s)", rec.Code, c.want, rec.Body.String())
			}
		})
	}

	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "text/plain")
	req.Header.Set("Authorization", "Bearer s3cret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("Content-Type 違い: %d", rec.Code)
	}

	for _, m := range []string{http.MethodGet, http.MethodDelete} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(m, "/mcp", nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s /mcp = %d, want 405", m, rec.Code)
		}
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("healthz = %d", rec.Code)
	}
}

func TestHTTPNoTokenNoOrigin(t *testing.T) {
	h := NewHTTPHandler(newMCP(t), HTTPConfig{})
	if rec := post(h, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, nil); rec.Code != http.StatusOK {
		t.Fatalf("トークン未設定なら認証なしで通る: %d", rec.Code)
	}
	if rec := post(h, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, map[string]string{"Origin": "http://localhost:3000"}); rec.Code != http.StatusForbidden {
		t.Fatalf("接続元の許可が空なら Origin 付きは拒否: %d", rec.Code)
	}
}
