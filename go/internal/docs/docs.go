// Package docs は、文書フォルダの中のテキスト文書だけを読み取り専用で扱う。
// 書き込み・削除・外部通信の機能は持たない。
package docs

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	MaxFileBytes    = 2 * 1024 * 1024 // 1ファイル2MBまで
	MaxLinesPerRead = 400             // 1回に読める行数の上限
	MaxSearchHits   = 50              // 検索結果の上限
)

var allowedExt = map[string]bool{".txt": true, ".md": true, ".csv": true}

// ToolError は、道具の実行は失敗したがサーバーは動き続ける種類の誤り。
type ToolError struct{ Msg string }

func (e *ToolError) Error() string { return e.Msg }

func toolErr(format string, a ...any) error { return &ToolError{Msg: fmt.Sprintf(format, a...)} }

// IsToolError は err が ToolError かどうかを返す。
func IsToolError(err error) bool {
	var te *ToolError
	return errors.As(err, &te)
}

// Store は1つの文書フォルダを表す。複数の要求から同時に使ってよい（状態を持たない）。
type Store struct {
	root string // 実体のパス（シンボリックリンクを解いたもの）
}

// Open は文書フォルダを開く。
func Open(root string) (*Store, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("文書フォルダが見つかりません: %s", root)
	}
	st, err := os.Stat(real)
	if err != nil || !st.IsDir() {
		return nil, fmt.Errorf("文書フォルダが見つかりません: %s", root)
	}
	return &Store{root: real}, nil
}

// Root は文書フォルダの実体のパスを返す。
func (s *Store) Root() string { return s.root }

// inside は full が文書フォルダの中にあるかを返す。
func (s *Store) inside(full string) bool {
	rel, err := filepath.Rel(s.root, full)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Resolve は相対パスを、文書フォルダの中の読めるファイルの実体パスに直す。
// シンボリックリンクで外へ出る場合も拒否する。
func (s *Store) Resolve(rel string) (string, error) {
	if strings.TrimSpace(rel) == "" {
		return "", toolErr("path を指定してください。")
	}
	if filepath.IsAbs(rel) {
		return "", toolErr("文書フォルダの外は読めません。")
	}
	joined := filepath.Join(s.root, filepath.FromSlash(rel))
	if !s.inside(joined) {
		return "", toolErr("文書フォルダの外は読めません。")
	}
	full, err := filepath.EvalSymlinks(joined)
	if err != nil {
		return "", toolErr("ファイルが見つかりません: %s", rel)
	}
	if !s.inside(full) {
		return "", toolErr("文書フォルダの外は読めません。")
	}
	st, err := os.Stat(full)
	if err != nil || !st.Mode().IsRegular() {
		return "", toolErr("ファイルが見つかりません: %s", rel)
	}
	if !allowedExt[strings.ToLower(filepath.Ext(full))] {
		return "", toolErr("読めるのは .txt .md .csv だけです。")
	}
	if st.Size() > MaxFileBytes {
		return "", toolErr("ファイルが大きすぎます（2MBまで）。")
	}
	return full, nil
}

// Doc は一覧の1件。
type Doc struct {
	Path  string // 文書フォルダからの相対パス（区切りは /）
	full  string
	Lines int
}

// List は読める文書を名前順に返す。
func (s *Store) List() ([]Doc, error) {
	var out []Doc
	err := filepath.WalkDir(s.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // 読めない場所は飛ばす
		}
		if d.IsDir() {
			return nil
		}
		if !allowedExt[strings.ToLower(filepath.Ext(d.Name()))] {
			return nil
		}
		full, err := filepath.EvalSymlinks(p)
		if err != nil || !s.inside(full) {
			return nil
		}
		st, err := os.Stat(full)
		if err != nil || !st.Mode().IsRegular() || st.Size() > MaxFileBytes {
			return nil
		}
		rel, _ := filepath.Rel(s.root, p)
		lines, err := readLines(full)
		if err != nil {
			return nil
		}
		out = append(out, Doc{Path: filepath.ToSlash(rel), full: full, Lines: len(lines)})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, err
}

// Hit は検索結果の1件。
type Hit struct {
	Path string
	Line int
	Text string
}

// Search は語句を含む行を返す（大文字小文字は区別しない）。truncated は上限で打ち切ったか。
func (s *Store) Search(query string) (hits []Hit, truncated bool, err error) {
	if strings.TrimSpace(query) == "" {
		return nil, false, toolErr("query を指定してください。")
	}
	q := strings.ToLower(query)
	list, err := s.List()
	if err != nil {
		return nil, false, err
	}
	for _, d := range list {
		lines, err := readLines(d.full)
		if err != nil {
			continue
		}
		for i, ln := range lines {
			if strings.Contains(strings.ToLower(ln), q) {
				hits = append(hits, Hit{Path: d.Path, Line: i + 1, Text: strings.TrimSpace(ln)})
				if len(hits) >= MaxSearchHits {
					return hits, true, nil
				}
			}
		}
	}
	return hits, false, nil
}

// Range は読み取り結果。
type Range struct {
	Path       string
	Total      int
	Start, End int
	Lines      []string
}

// Read は指定した行だけを返す。start, end が 0 のときは省略扱い。
func (s *Store) Read(rel string, start, end int) (*Range, error) {
	full, err := s.Resolve(rel)
	if err != nil {
		return nil, err
	}
	lines, err := readLines(full)
	if err != nil {
		return nil, toolErr("ファイルを読めません: %s", rel)
	}
	total := len(lines)
	if total == 0 {
		return &Range{Path: rel, Total: 0}, nil
	}
	if start == 0 {
		start = 1
	}
	if end == 0 {
		end = min(total, start+MaxLinesPerRead-1)
	}
	if start < 1 || end < start {
		return nil, toolErr("start_line と end_line は 1 以上で、start_line ≦ end_line にしてください。")
	}
	if start > total {
		return nil, toolErr("%s は%d行しかありません。", rel, total)
	}
	end = min(end, total, start+MaxLinesPerRead-1)
	return &Range{Path: rel, Total: total, Start: start, End: end, Lines: lines[start-1 : end]}, nil
}

// readLines はUTF-8として読み、先頭のBOMを除き、行に分ける（Python の splitlines と同じく末尾の空行は数えない）。
func readLines(full string) ([]string, error) {
	b, err := os.ReadFile(full)
	if err != nil {
		return nil, err
	}
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	var out []string
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64*1024), MaxFileBytes+1)
	for sc.Scan() {
		out = append(out, strings.TrimSuffix(sc.Text(), "\r"))
	}
	return out, sc.Err()
}
