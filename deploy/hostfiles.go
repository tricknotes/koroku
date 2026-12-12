// Package deploy holds the files koroku puts on its host: provision.sh
// installs them from this directory, and koroku upgrade from the copies
// embedded in the new binary (ARCHITECTURE 10.10).
package deploy

import "embed"

// files are the host files, as they are in this directory.
//
//go:embed koroku.service caddy-koroku.conf caddy-initial.json
var files embed.FS

// HostFile is one file koroku puts on the host.
type HostFile struct {
	// Name is the file in this directory.
	Name string
	// Path is where it goes on the host; provision.sh uses the same paths.
	Path string
	// Unit marks a systemd unit or drop-in: systemd reads it again only
	// after daemon-reload.
	Unit bool
}

// CaddyDropIn is the drop-in of caddy.service. It applies only to a new
// Caddy process.
const CaddyDropIn = "/etc/systemd/system/caddy.service.d/koroku.conf"

// HostFiles lists the files in the order they are installed.
var HostFiles = []HostFile{
	{Name: "koroku.service", Path: "/etc/systemd/system/koroku.service", Unit: true},
	{Name: "caddy-koroku.conf", Path: CaddyDropIn, Unit: true},
	{Name: "caddy-initial.json", Path: "/etc/caddy/koroku-initial.json"},
}

// Content is the embedded content of a host file.
func (f HostFile) Content() ([]byte, error) {
	return files.ReadFile(f.Name)
}
