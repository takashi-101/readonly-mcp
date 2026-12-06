package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// AccessLog は、読んだ記録（いつ・どの道具で・どのファイルの何行目か）を JSON Lines で追記する。
// 複数の要求から同時に書いても行が混ざらないよう、排他して書く。
type AccessLog struct {
	mu  sync.Mutex
	f   *os.File
	now func() time.Time
}

// OpenAccessLog は記録ファイルを追記で開く（フォルダが無ければ作る）。
func OpenAccessLog(path string) (*AccessLog, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	return &AccessLog{f: f, now: time.Now}, nil
}

// Write は1件を記録する。l が nil のときは何もしない。記録の失敗で道具の応答は止めない。
func (l *AccessLog) Write(tool string, detail map[string]any) {
	if l == nil {
		return
	}
	entry := map[string]any{
		"time_utc": l.now().UTC().Format("2006-01-02T15:04:05+00:00"),
		"tool":     tool,
	}
	for k, v := range detail {
		entry[k] = v
	}
	b, err := json.Marshal(entry)
	if err != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_, _ = l.f.Write(append(b, '\n'))
}

// Close は記録ファイルを閉じる。
func (l *AccessLog) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.f.Close()
}
