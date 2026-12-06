package docs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newTree は、文書フォルダと、その外に置いた秘密のファイルを作る。
func newTree(t *testing.T) (root, outside string) {
	t.Helper()
	base := t.TempDir()
	root = filepath.Join(base, "docs")
	outside = filepath.Join(base, "secret.txt")
	must(t, os.MkdirAll(filepath.Join(root, "sub"), 0o755))
	must(t, os.WriteFile(filepath.Join(root, "a.md"), []byte("\xef\xbb\xbf一行目\n記録を残す\r\n三行目\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(root, "sub", "b.txt"), []byte("Alpha\nbeta 記録\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(root, "c.exe"), []byte("x"), 0o644))
	must(t, os.WriteFile(filepath.Join(root, "empty.csv"), nil, 0o644))
	must(t, os.WriteFile(outside, []byte("secret\n"), 0o644))
	return root, outside
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestList(t *testing.T) {
	root, _ := newTree(t)
	s, err := Open(root)
	must(t, err)
	list, err := s.List()
	must(t, err)
	var got []string
	for _, d := range list {
		got = append(got, d.Path)
	}
	want := "a.md,empty.csv,sub/b.txt"
	if strings.Join(got, ",") != want {
		t.Fatalf("List = %v, want %s", got, want)
	}
	if list[0].Lines != 3 {
		t.Errorf("a.md の行数 = %d, want 3", list[0].Lines)
	}
}

func TestSearchCaseInsensitive(t *testing.T) {
	root, _ := newTree(t)
	s, _ := Open(root)
	hits, truncated, err := s.Search("ALPHA")
	must(t, err)
	if truncated || len(hits) != 1 || hits[0].Path != "sub/b.txt" || hits[0].Line != 1 {
		t.Fatalf("hits = %+v", hits)
	}
	hits, _, _ = s.Search("記録")
	if len(hits) != 2 {
		t.Fatalf("記録 の件数 = %d, want 2", len(hits))
	}
	if _, _, err := s.Search("  "); !IsToolError(err) {
		t.Errorf("空の検索語は ToolError になるべき: %v", err)
	}
}

func TestSearchLimit(t *testing.T) {
	root := t.TempDir()
	must(t, os.WriteFile(filepath.Join(root, "many.txt"), []byte(strings.Repeat("hit\n", MaxSearchHits+10)), 0o644))
	s, _ := Open(root)
	hits, truncated, err := s.Search("hit")
	must(t, err)
	if len(hits) != MaxSearchHits || !truncated {
		t.Fatalf("len=%d truncated=%v", len(hits), truncated)
	}
}

func TestRead(t *testing.T) {
	root, _ := newTree(t)
	s, _ := Open(root)
	cases := []struct {
		name       string
		path       string
		start, end int
		wantStart  int
		wantEnd    int
		wantErr    bool
	}{
		{"全体", "a.md", 0, 0, 1, 3, false},
		{"指定行", "a.md", 2, 2, 2, 2, false},
		{"末尾を超える終了行は切り詰め", "a.md", 2, 99, 2, 3, false},
		{"開始行が行数を超える", "a.md", 5, 0, 0, 0, true},
		{"開始 > 終了", "a.md", 3, 2, 0, 0, true},
		{"拡張子が対象外", "c.exe", 0, 0, 0, 0, true},
		{"存在しない", "nope.md", 0, 0, 0, 0, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, err := s.Read(c.path, c.start, c.end)
			if c.wantErr {
				if !IsToolError(err) {
					t.Fatalf("ToolError を期待: %v", err)
				}
				return
			}
			must(t, err)
			if r.Start != c.wantStart || r.End != c.wantEnd {
				t.Fatalf("範囲 = %d〜%d, want %d〜%d", r.Start, r.End, c.wantStart, c.wantEnd)
			}
		})
	}
	r, err := s.Read("a.md", 1, 1)
	must(t, err)
	if r.Lines[0] != "一行目" {
		t.Errorf("BOM が残っている: %q", r.Lines[0])
	}
	r, err = s.Read("empty.csv", 0, 0)
	must(t, err)
	if r.Total != 0 {
		t.Errorf("空ファイルの行数 = %d", r.Total)
	}
}

func TestReadLimit(t *testing.T) {
	root := t.TempDir()
	must(t, os.WriteFile(filepath.Join(root, "long.txt"), []byte(strings.Repeat("x\n", 1000)), 0o644))
	s, _ := Open(root)
	r, err := s.Read("long.txt", 0, 0)
	must(t, err)
	if len(r.Lines) != MaxLinesPerRead {
		t.Fatalf("1回に読めた行数 = %d, want %d", len(r.Lines), MaxLinesPerRead)
	}
}

func TestRejectOutside(t *testing.T) {
	root, outside := newTree(t)
	s, _ := Open(root)
	for _, p := range []string{"../secret.txt", "sub/../../secret.txt", outside, "", "   "} {
		if _, err := s.Read(p, 0, 0); !IsToolError(err) {
			t.Errorf("%q は拒否されるべき: %v", p, err)
		}
	}
}

func TestRejectSymlinkEscape(t *testing.T) {
	root, outside := newTree(t)
	link := filepath.Join(root, "link.txt")
	if err := os.Symlink(outside, link); err != nil {
		t.Skip("シンボリックリンクを作れない環境:", err)
	}
	s, _ := Open(root)
	if _, err := s.Read("link.txt", 0, 0); !IsToolError(err) {
		t.Fatalf("外を指すリンクは拒否されるべき: %v", err)
	}
	list, _ := s.List()
	for _, d := range list {
		if d.Path == "link.txt" {
			t.Fatal("外を指すリンクが一覧に出ている")
		}
	}
}

func TestRejectTooLarge(t *testing.T) {
	root := t.TempDir()
	must(t, os.WriteFile(filepath.Join(root, "big.txt"), make([]byte, MaxFileBytes+1), 0o644))
	s, _ := Open(root)
	if _, err := s.Read("big.txt", 0, 0); !IsToolError(err) {
		t.Fatalf("2MB超は拒否されるべき: %v", err)
	}
}

func TestOpenMissing(t *testing.T) {
	if _, err := Open(filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Fatal("存在しないフォルダは誤りになるべき")
	}
}
