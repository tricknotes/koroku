package caddy

import (
	"os"
	"path/filepath"
	"sort"
	"testing"
)

func TestDiscardAccessLog(t *testing.T) {
	dir := t.TempDir()
	files := []string{
		// The app that is gone.
		"shop.log",
		"shop-2026-01-02T03-04-05.678-size.log",
		"shop-2026-01-02T03-04-05.678-size.log.gz",
		"shop-2026-01-02T03-04-05.678-size_1.log.gz",
		"shop-2026-01-02T03-04-05.678-time.log.gz",
		"shop-2026-01-02T03-04-05.678.log.gz",
		// Other apps whose slug starts with the same letters.
		"shop-staging.log",
		"shop-staging-2026-01-02T03-04-05.678-size.log.gz",
		"shop-2026.log",
		"shop-2026-2026-01-02T03-04-05.678-size.log.gz",
		"shop-2026-01-02.log",
		"shopping.log",
		"shopping-2026-01-02T03-04-05.678-size.log.gz",
		"workshop.log",
		"workshop-2026-01-02T03-04-05.678-size.log.gz",
		// Not written by the proxy.
		"shop.log.bak",
		"shop-notes.txt",
	}
	for _, name := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("entry\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A directory with the name of a rotated file is left alone.
	if err := os.Mkdir(filepath.Join(dir, "shop-2026-01-02T03-04-06.000-size.log"), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := DiscardAccessLog(dir, "shop"); err != nil {
		t.Fatal(err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, entry := range entries {
		got = append(got, entry.Name())
	}
	want := []string{
		"shop.log",
		"shop-staging.log",
		"shop-staging-2026-01-02T03-04-05.678-size.log.gz",
		"shop-2026.log",
		"shop-2026-2026-01-02T03-04-05.678-size.log.gz",
		"shop-2026-01-02.log",
		"shopping.log",
		"shopping-2026-01-02T03-04-05.678-size.log.gz",
		"workshop.log",
		"workshop-2026-01-02T03-04-05.678-size.log.gz",
		"shop.log.bak",
		"shop-notes.txt",
		"shop-2026-01-02T03-04-06.000-size.log",
	}
	sort.Strings(got)
	sort.Strings(want)
	if len(got) != len(want) {
		t.Fatalf("files left:\n got  %q\n want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("files left:\n got  %q\n want %q", got, want)
		}
	}

	// The log stays, empty, for a proxy that still has it open.
	for name, size := range map[string]int64{"shop.log": 0, "shop-staging.log": 6, "shop-2026.log": 6} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() != size {
			t.Errorf("%s holds %d bytes, want %d", name, info.Size(), size)
		}
	}
}

// An app that never had a request has no log, and a host without access
// logs has no directory.
func TestDiscardAccessLogWithNothingToDiscard(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{dir, filepath.Join(dir, "missing"), ""} {
		if err := DiscardAccessLog(d, "shop"); err != nil {
			t.Errorf("dir %q: %v", d, err)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("created %d files", len(entries))
	}
}
