package errorpage

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestWriteDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pages")
	if err := WriteDir(dir, map[string]string{"blog": "<b>1</b>", "shop": "<b>shop</b>"}); err != nil {
		t.Fatal(err)
	}
	if got := names(t, dir); !slices.Equal(got, []string{"blog.error.html", "shop.error.html"}) {
		t.Fatalf("files = %v", got)
	}
	// Caddy runs as another user.
	for path, want := range map[string]os.FileMode{dir: 0o755, filepath.Join(dir, "blog.error.html"): 0o644} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&want != want {
			t.Errorf("%s has mode %v, want %v", path, info.Mode().Perm(), want)
		}
	}

	// A change replaces the page; one that is gone and one a crash left
	// half-written are removed; a file of someone else stays.
	for _, name := range []string{"index.html", ".123.error.html"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := WriteDir(dir, map[string]string{"blog": "<b>2</b>"}); err != nil {
		t.Fatal(err)
	}
	if got := names(t, dir); !slices.Equal(got, []string{"blog.error.html", "index.html"}) {
		t.Errorf("files = %v", got)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "blog.error.html")); string(got) != "<b>2</b>" {
		t.Errorf("blog = %q", got)
	}

	// An unchanged page is not written again.
	before, _ := os.Stat(filepath.Join(dir, "blog.error.html"))
	if err := WriteDir(dir, map[string]string{"blog": "<b>2</b>"}); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.Stat(filepath.Join(dir, "blog.error.html")); !os.SameFile(before, after) {
		t.Error("an unchanged page was replaced")
	}
}

func TestWriteDirReportsWhatFailed(t *testing.T) {
	dir := t.TempDir()
	// A directory in the way of one page does not keep the other from
	// being written.
	if err := os.MkdirAll(filepath.Join(dir, "blog.error.html", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteDir(dir, map[string]string{"blog": "a", "shop": "b"}); err == nil {
		t.Error("no error")
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "shop.error.html")); string(got) != "b" {
		t.Errorf("shop = %q", got)
	}
}
