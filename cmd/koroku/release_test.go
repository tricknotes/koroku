package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tricknotes/koroku/internal/runner"
)

// fakeReleases serves the GitHub API and the release downloads of one
// release.
type fakeReleases struct {
	latest  string
	archive []byte
	sums    string
	hits    []string
}

func newFakeReleases(t *testing.T, tag string, binary []byte) (*fakeReleases, *releaseSource) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	dir := archiveName(tag) + "/"
	for _, f := range []struct {
		name string
		data []byte
	}{{dir + "deploy/provision.sh", []byte("#!/bin/sh\n")}, {dir + "koroku", binary}} {
		if err := tw.WriteHeader(&tar.Header{Name: f.name, Mode: 0o755, Size: int64(len(f.data)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(f.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	f := &fakeReleases{
		latest:  tag,
		archive: buf.Bytes(),
		sums:    hex.EncodeToString(sum[:]) + "  " + archiveName(tag) + ".tar.gz\n",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits = append(f.hits, r.URL.Path)
		prefix := "/octo/koroku/releases/download/" + tag + "/"
		switch r.URL.Path {
		case "/api/repos/octo/koroku/releases/latest":
			_, _ = io.WriteString(w, `{"tag_name": "`+f.latest+`", "name": "whatever"}`)
		case prefix + "SHA256SUMS":
			_, _ = io.WriteString(w, f.sums)
		case prefix + archiveName(tag) + ".tar.gz":
			_, _ = w.Write(f.archive)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	src, err := newReleaseSource("octo/koroku")
	if err != nil {
		t.Fatal(err)
	}
	src.api, src.web = srv.URL+"/api", srv.URL
	return f, src
}

func TestReleaseFetch(t *testing.T) {
	_, src := newFakeReleases(t, "v1.2.0", []byte("new binary"))
	ctx := context.Background()
	tag, err := src.latestTag(ctx)
	if err != nil || tag != "v1.2.0" {
		t.Fatalf("latest = %q, %v", tag, err)
	}
	var out bytes.Buffer
	binary, err := src.fetch(ctx, tag, t.TempDir(), &out)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if got, _ := os.ReadFile(binary); string(got) != "new binary" {
		t.Errorf("binary = %q", got)
	}
	if info, _ := os.Stat(binary); info.Mode().Perm() != 0o755 {
		t.Errorf("mode = %v", info.Mode())
	}
	if !strings.Contains(out.String(), "Checked koroku_v1.2.0_linux_amd64.tar.gz against SHA256SUMS.") {
		t.Errorf("output:\n%s", &out)
	}
}

// An archive that does not match SHA256SUMS is not unpacked.
func TestReleaseFetchRefusesAChecksumMismatch(t *testing.T) {
	f, src := newFakeReleases(t, "v1.2.0", []byte("new binary"))
	f.archive = append(f.archive, 0)
	dir := t.TempDir()
	_, err := src.fetch(context.Background(), "v1.2.0", dir, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "does not match SHA256SUMS") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "koroku")); !os.IsNotExist(err) {
		t.Errorf("binary written: %v", err)
	}
}

func TestReleaseFetchUnknownTag(t *testing.T) {
	_, src := newFakeReleases(t, "v1.2.0", []byte("new binary"))
	for tag, want := range map[string]string{
		"v9.9.9":      "is it published?",
		"../../etc":   "is not a koroku version",
		"main":        "is not a koroku version",
		"v1.2.0/../x": "is not a koroku version",
	} {
		if _, err := src.fetch(context.Background(), tag, t.TempDir(), io.Discard); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", tag, err, want)
		}
	}
	if _, err := newReleaseSource("octo/koroku/x"); err == nil {
		t.Error("a repository with two slashes was taken")
	}
}

// -latest downloads the latest release and upgrades to its binary; when it
// runs already, nothing is downloaded.
func TestUpgradeToTheLatestRelease(t *testing.T) {
	f, src := newFakeReleases(t, "v1.0.0", []byte("new binary"))
	u, ctl, run, out, _ := newUpgradeFixture(t, 0)
	handler := run.Handler
	dataDir := t.TempDir()
	var binary string
	run.Handler = func(ctx context.Context, cmd runner.Cmd) (string, error) {
		if strings.HasPrefix(cmd.Name, dataDir) {
			binary = cmd.Name
			cmd.Name = filepath.Join(filepath.Dir(u.target), "koroku.new")
		}
		return handler(ctx, cmd)
	}
	ctl.version = "0.9.0"
	if err := u.runRelease(context.Background(), src, "", dataDir); err != nil {
		t.Fatalf("upgrade: %v\n%s", err, out)
	}
	if got, _ := os.ReadFile(u.target); string(got) != "new binary" {
		t.Errorf("target = %q", got)
	}
	if !strings.HasPrefix(binary, dataDir) {
		t.Errorf("the release binary was not run: %q", binary)
	}
	if entries, _ := os.ReadDir(dataDir); len(entries) != 0 {
		t.Errorf("left behind in the data directory: %v", entries)
	}

	ctl.version = "v1.0.0"
	f.hits = nil
	out.Reset()
	if err := u.runRelease(context.Background(), src, "", dataDir); err != nil {
		t.Fatal(err)
	}
	if len(f.hits) != 1 || !strings.Contains(out.String(), "koroku v1.0.0 is running already") {
		t.Errorf("hits %v, output:\n%s", f.hits, out)
	}
}
