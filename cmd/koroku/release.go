package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// The releases koroku upgrade -latest and -version take (ARCHITECTURE
// 10.10): a tar.gz per tag with the binary and deploy/, and SHA256SUMS.
const (
	defaultReleaseRepo = "tricknotes/koroku"
	// maxArchiveBytes bounds a download; a release is some tens of MB.
	maxArchiveBytes = 512 << 20
	releaseTimeout  = 10 * time.Minute
)

var (
	releaseTagPattern  = regexp.MustCompile(`^v[0-9][0-9A-Za-z.+-]*$`)
	releaseRepoPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
)

// releaseSource reads the releases of a GitHub repository.
type releaseSource struct {
	client *http.Client
	// api and web are the GitHub API and the site; tests point them at a
	// local server.
	api, web string
	repo     string
}

func newReleaseSource(repo string) (*releaseSource, error) {
	if !releaseRepoPattern.MatchString(repo) {
		return nil, fmt.Errorf("-repo %q: want <owner>/<name>", repo)
	}
	return &releaseSource{
		client: &http.Client{Timeout: releaseTimeout},
		api:    "https://api.github.com",
		web:    "https://github.com",
		repo:   repo,
	}, nil
}

// archiveName is the tar.gz of a release, and the directory inside it.
func archiveName(tag string) string {
	return "koroku_" + tag + "_linux_amd64"
}

// latestTag is the tag of the latest published release.
func (r *releaseSource) latestTag(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.api+"/repos/"+r.repo+"/releases/latest", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := r.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("read the latest release of %s: %w", r.repo, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return "", fmt.Errorf("%s has no published release", r.repo)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("read the latest release of %s: %s", r.repo, resp.Status)
	}
	var body struct {
		TagName string `json:"tag_name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return "", fmt.Errorf("read the latest release of %s: %w", r.repo, err)
	}
	if !releaseTagPattern.MatchString(body.TagName) {
		return "", fmt.Errorf("the latest release of %s has the tag %q, which is not a koroku version", r.repo, body.TagName)
	}
	return body.TagName, nil
}

// fetch downloads the release archive of tag into dir, checks it against
// the release's SHA256SUMS and returns the path of the koroku binary taken
// out of it.
func (r *releaseSource) fetch(ctx context.Context, tag, dir string, out io.Writer) (string, error) {
	if !releaseTagPattern.MatchString(tag) {
		return "", fmt.Errorf("%q is not a koroku version (like v0.2.0)", tag)
	}
	ctx, cancel := context.WithTimeout(ctx, releaseTimeout)
	defer cancel()
	archive := archiveName(tag) + ".tar.gz"
	sums, err := r.download(ctx, tag, "SHA256SUMS", 1<<20)
	if err != nil {
		return "", err
	}
	want, err := checksumOf(sums, archive)
	if err != nil {
		return "", fmt.Errorf("SHA256SUMS of %s: %w", tag, err)
	}
	fmt.Fprintf(out, "Downloading %s from %s.\n", archive, r.repo)
	data, err := r.download(ctx, tag, archive, maxArchiveBytes)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != want {
		return "", fmt.Errorf("%s does not match SHA256SUMS (%s, want %s); nothing was changed", archive, got, want)
	}
	fmt.Fprintf(out, "Checked %s against SHA256SUMS.\n", archive)
	binary := filepath.Join(dir, "koroku")
	if err := extractBinary(data, archiveName(tag)+"/koroku", binary); err != nil {
		return "", fmt.Errorf("%s: %w", archive, err)
	}
	return binary, nil
}

func (r *releaseSource) download(ctx context.Context, tag, name string, limit int64) ([]byte, error) {
	url := r.web + "/" + r.repo + "/releases/download/" + tag + "/" + name
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download %s of %s: %w", name, tag, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("the release %s of %s has no %s (is it published?)", tag, r.repo, name)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s of %s: %s", name, tag, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("download %s of %s: %w", name, tag, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("download %s of %s: larger than %d bytes", name, tag, limit)
	}
	return data, nil
}

// checksumOf finds a file's SHA-256 in the output of sha256sum.
func checksumOf(sums []byte, name string) (string, error) {
	scanner := bufio.NewScanner(bytes.NewReader(sums))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == name {
			if sum := strings.ToLower(fields[0]); len(sum) == 64 {
				return sum, nil
			}
		}
	}
	return "", fmt.Errorf("no line for %s", name)
}

// extractBinary writes the regular file member of a tar.gz to dst.
func extractBinary(data []byte, member, dst string) error {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("no %s inside", member)
		}
		if err != nil {
			return err
		}
		if h.Name != member && h.Name != "./"+member {
			continue
		}
		if h.Typeflag != tar.TypeReg {
			return fmt.Errorf("%s is not a regular file", member)
		}
		f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
		if err != nil {
			return err
		}
		if _, err := io.Copy(f, io.LimitReader(tr, maxArchiveBytes)); err != nil {
			_ = f.Close()
			return err
		}
		return f.Close()
	}
}
