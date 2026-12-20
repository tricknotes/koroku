package compose

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Compose reads more than the file it is given: `include` loads other
// Compose files, each with an env file of its own for interpolation,
// `extends.file` copies a service from another file, and a service's
// `label_file` is read into its labels. All of that happens while the
// project is loaded, so nothing of it is left in the normalized project
// that CheckPolicy inspects, or it is too late by then: an include whose
// env file is another app's env file puts that app's secrets into this
// app's containers, an include from a Git or OCI address is fetched again
// by every later Compose command, so the content that is checked need not
// be the content that runs, and a file Compose cannot parse is quoted in
// its error. ScanFiles therefore reads the files themselves, before
// Compose does.
//
// What Compose does with these files, as observed with Compose 5.8.1
// (`docker compose --env-file ... config --no-env-resolution`):
//
//   - Relative paths in a file are resolved against the project directory
//     the file is loaded with, which need not be the directory the file is
//     in. The main file has its own directory. Every file of one include
//     entry has the directory of the entry's first path. A file named by
//     extends.file has its own directory. Paths are joined as written:
//     `..` is removed before any link is followed, and a file that is a
//     link keeps the directory the link is in.
//   - The files of an include entry are interpolated with the `.env` of
//     their project directory, when that is anything but a directory, on
//     top of the variables Compose was started with (--env-file wins for a
//     variable that is in both). A link is followed and a fifo is waited
//     on. --env-file only turns the `.env` of the main file off.
//   - extends.file does not read a `.env`, and an `include` in a file that
//     is only reached by extends.file is not loaded.
//   - A dotenv line that cannot be parsed fails the command with a message
//     that can quote the line (`unterminated quoted value "...`).

// maxScannedFiles and maxScannedBytes bound what ScanFiles reads; Compose
// files are small and few.
const (
	maxScannedFiles = 100
	maxScannedBytes = 4 << 20
)

// remoteLocation matches what Compose loads from elsewhere: a URL (https,
// ssh, git, oci, ...) or the scp form of a Git address.
var remoteLocation = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.-]*://|[^/]+@[^/]+:)`)

// ScanFiles checks the Compose file of a release, and every file it pulls
// in with include or extends.file, against what koroku allows Compose to
// read while it loads the project: plain paths to files inside the
// checkout, without an env file or project directory of their own, no
// `.env` beside an included file that leads out of the checkout, and no
// label_file. composeFile is relative to releaseDir. Every finding is
// relaxable. A file that cannot be read as YAML is a finding too: what
// koroku cannot read, it cannot vouch for.
func ScanFiles(releaseDir, composeFile string) []Violation {
	s := scanFiles(releaseDir, composeFile)
	sort.SliceStable(s.found, func(i, j int) bool { return s.found[i].Message < s.found[j].Message })
	return s.found
}

// CheckColoredNames reports the services named like a coloured copy of the
// public service web (RuleBlueGreen) in the files ScanFiles reads. The
// normalized project that CheckBlueGreen sees leaves out a service behind a
// profile, but Compose still lays the override's coloured copy over it, and
// the override clears the profiles of the result: the repository's
// definition would run as the public service.
func CheckColoredNames(releaseDir, composeFile, web string) []Violation {
	s := scanFiles(releaseDir, composeFile)
	var found []Violation
	for _, colored := range ColoredNames(web) {
		if s.services[colored] {
			found = append(found, coloredNameTaken(colored))
		}
	}
	return found
}

func scanFiles(releaseDir, composeFile string) *fileScan {
	s := &fileScan{root: resolvePath(releaseDir), seen: map[string]bool{}, dotenvs: map[string]bool{}, services: map[string]bool{}}
	main := filepath.Join(s.root, composeFile)
	s.file(main, filepath.Dir(main))
	return s
}

type fileScan struct {
	root string
	// seen has the files that were scanned, each with the project
	// directory it was scanned with.
	seen map[string]bool
	// dotenvs has the `.env` files that were checked.
	dotenvs map[string]bool
	found   []Violation
	// services are the names of the services the files define, whether
	// Compose loads the file into the project (include) or copies single
	// services from it (extends.file).
	services map[string]bool
}

func (s *fileScan) add(rule, format string, args ...any) {
	s.found = append(s.found, Violation{Rule: rule, Message: fmt.Sprintf(format, args...), Relaxable: true})
}

// name renders a path of the checkout for a message.
func (s *fileScan) name(path string) string {
	if rel, err := filepath.Rel(s.root, path); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return path
}

// file scans one Compose file. path is the file as Compose names it (links
// not followed) and projectDir the directory Compose resolves the file's
// relative paths against.
func (s *fileScan) file(path, projectDir string) {
	key := path + "\x00" + projectDir
	if s.seen[key] {
		return
	}
	if len(s.seen) >= maxScannedFiles {
		s.add(RuleUnsupported, "the Compose files include more than %d files", maxScannedFiles)
		return
	}
	s.seen[key] = true

	f, err := os.Open(path)
	if err != nil {
		// A missing file is Compose's to report.
		return
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxScannedBytes+1))
	if err != nil || len(data) > maxScannedBytes {
		s.add(RuleUnsupported, "%s cannot be read as a Compose file (larger than %d MiB or unreadable)", s.name(path), maxScannedBytes>>20)
		return
	}
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	for {
		var doc map[string]any
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			// The error may quote the file, which is repository content
			// and may be anything; the name is enough.
			s.add(RuleUnsupported, "%s is not a YAML file koroku can read", s.name(path))
			return
		}
		s.document(path, projectDir, doc)
	}
}

func (s *fileScan) document(path, projectDir string, doc map[string]any) {
	if include, ok := doc["include"]; ok && include != nil {
		entries, ok := include.([]any)
		if !ok {
			s.add(RuleUnsupported, "include in %s is not a list", s.name(path))
		}
		for _, entry := range entries {
			switch e := entry.(type) {
			case string:
				s.include(path, projectDir, []any{e})
			case map[string]any:
				for _, key := range []string{"env_file", "project_directory"} {
					if v, ok := e[key]; ok && v != nil {
						s.add(RuleUnsupported, "include in %s sets %s, which is not allowed (an included file reads the app's variables like the file that includes it)", s.name(path), key)
					}
				}
				switch p := e["path"].(type) {
				case string:
					s.include(path, projectDir, []any{p})
				case []any:
					s.include(path, projectDir, p)
				default:
					s.add(RuleUnsupported, "include in %s has an entry without a path", s.name(path))
				}
			default:
				s.add(RuleUnsupported, "include in %s has an entry koroku cannot read", s.name(path))
			}
		}
	}
	services, _ := doc["services"].(map[string]any)
	for name, service := range services {
		s.services[name] = true
		svc, _ := service.(map[string]any)
		if v, ok := svc["label_file"]; ok && v != nil {
			s.add(RuleUnsupported, "service %q in %s sets label_file, which is not allowed (Compose reads the file, wherever it is, while it loads the project)", name, s.name(path))
		}
		extends, _ := svc["extends"].(map[string]any)
		if file, ok := extends["file"]; ok && file != nil {
			if str, ok := file.(string); ok {
				if target, ok := s.locate("extends.file", path, projectDir, str); ok {
					s.file(target, filepath.Dir(target))
				}
			} else {
				s.add(RuleUnsupported, "extends.file in %s is not a string", s.name(path))
			}
		}
	}
}

// include checks the paths of one include entry of the file from and scans
// the files they name.
func (s *fileScan) include(from, projectDir string, paths []any) {
	// Without the first path there is no telling which directory Compose
	// reads the others with, so they are then checked but not scanned.
	included := ""
	for i, item := range paths {
		target, ok := item.(string)
		if !ok {
			s.add(RuleUnsupported, "include in %s has a path that is not a string", s.name(from))
			continue
		}
		path, ok := s.locate("include", from, projectDir, target)
		if !ok {
			continue
		}
		if i == 0 {
			included = filepath.Dir(path)
			s.dotenv(from, included)
		}
		if included != "" {
			s.file(path, included)
		}
	}
}

// dotenv checks the `.env` that Compose reads for the files of an include
// entry whose project directory is dir. A regular file of the checkout is
// repository content like the Compose file beside it: it sets nothing the
// Compose file could not say itself. Anything else is refused without
// being opened: a link out of the checkout brings in a host file, a link
// that leads nowhere may lead somewhere by the time Compose runs, and a
// fifo makes Compose wait.
func (s *fileScan) dotenv(from, dir string) {
	path := filepath.Join(dir, ".env")
	if s.dotenvs[path] {
		return
	}
	s.dotenvs[path] = true
	if _, err := os.Lstat(path); err != nil {
		return
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil && isInside(s.root, resolved) {
		if info, err := os.Stat(resolved); err == nil && info.Mode().IsRegular() {
			return
		}
	}
	s.add(RuleFileOutside, "include in %s makes Compose read %s, which is not a regular file inside the repository checkout", s.name(from), s.name(path))
}

// locate checks one path that the file from pulls in and returns the file
// as Compose names it. ok is false when the path is refused or empty.
func (s *fileScan) locate(what, from, projectDir, target string) (path string, ok bool) {
	switch {
	case target == "":
		return "", false
	case strings.Contains(target, "$"):
		// Compose interpolates these paths, so the text says nothing about
		// the file that is read.
		s.add(RuleUnsupported, "%s in %s uses a variable (%s); write the path itself", what, s.name(from), target)
		return "", false
	case remoteLocation.MatchString(target):
		s.add(RuleUnsupported, "%s in %s loads %s from outside the repository, which is not allowed", what, s.name(from), target)
		return "", false
	}
	path = filepath.Clean(target)
	if !filepath.IsAbs(path) {
		path = filepath.Join(projectDir, path)
	}
	resolved := resolvePath(path)
	if !isInside(s.root, resolved) {
		s.add(RuleFileOutside, "%s in %s reads %s, which is outside the repository checkout", what, s.name(from), target)
		return "", false
	}
	if info, err := os.Stat(resolved); err == nil && info.IsDir() {
		s.add(RuleUnsupported, "%s in %s names the directory %s; name the Compose file", what, s.name(from), target)
		return "", false
	}
	return path, true
}
