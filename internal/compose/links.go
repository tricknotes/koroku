package compose

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// LinkNetworkPrefix starts the names of the networks koroku makes for links
// between apps (ARCHITECTURE 6.4). Slugs have no underscore, so it is never
// the start of an app's own network (koroku-<slug>_...).
const LinkNetworkPrefix = "korokulink_"

// LinkNetwork is the network of the link name of the calling app.
func LinkNetwork(slug, name string) string { return LinkNetworkPrefix + slug + "_" + name }

var dnsLabelPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// ValidLinkName reports whether name can be the name of a link: one DNS
// label.
func ValidLinkName(name string) bool { return dnsLabelPattern.MatchString(name) }

// LinkCall is a link the app calls another app through.
type LinkCall struct {
	Name     string
	Services []string
}

// LinkRoles is how an app takes part in links.
type LinkRoles struct {
	// WebService is the public service, the one other apps reach.
	WebService string
	Calls      []LinkCall
	// CalledAs are the names other apps gave to this one.
	CalledAs []string
}

// dnsNames are the names the service has on the app's own networks.
func dnsNames(service string, svc Service) []string {
	names := []string{service}
	if svc.ContainerName != "" {
		names = append(names, svc.ContainerName)
	}
	if svc.Hostname != "" {
		names = append(names, svc.Hostname)
	}
	for _, raw := range svc.Networks {
		var network struct {
			Aliases []string `json:"aliases"`
		}
		// null for a network joined without settings.
		if json.Unmarshal(raw, &network) == nil {
			names = append(names, network.Aliases...)
		}
	}
	return names
}

// CheckLinks reports what in p would mix up the names of linked apps
// (ARCHITECTURE 6.4). The findings affect the app at the other end, so the
// relax flag does not waive them. Services of a link that p does not have
// are no finding: they are not attached.
func CheckLinks(p Project, roles LinkRoles) []Violation {
	var linked []string
	for _, call := range roles.Calls {
		linked = append(linked, call.Services...)
	}
	if len(roles.CalledAs) > 0 {
		linked = append(linked, roles.WebService)
	}
	slices.Sort(linked)
	var found []Violation
	for _, name := range slices.Compact(linked) {
		svc, ok := p.Services[name]
		if !ok {
			continue
		}
		for _, setting := range []struct{ key, value, why string }{
			{"container_name", svc.ContainerName, "it becomes a name on the link's network"},
			{"hostname", svc.Hostname, "it becomes a name on the link's network"},
			{"network_mode", svc.NetworkMode, "the service has no network of its own to join the link's"},
		} {
			if setting.value != "" {
				found = append(found, Violation{Service: name, Rule: RuleLinkService,
					Message: fmt.Sprintf("a linked service cannot set %s: %s", setting.key, setting.why)})
			}
		}
	}

	// own maps the names of the app's services to the service.
	own, others := map[string]string{}, map[string]string{}
	colored := ColoredNames(roles.WebService)
	for _, service := range p.ServiceNames() {
		for _, name := range dnsNames(service, p.Services[service]) {
			own[name] = service
			if service != roles.WebService && !slices.Contains(colored, service) {
				others[name] = service
			}
		}
	}
	for _, call := range roles.Calls {
		if service, ok := own[call.Name]; ok {
			found = append(found, Violation{Service: service, Rule: RuleLinkName,
				Message: fmt.Sprintf("the link %q has the name of this service; while the service is stopped, the name would lead to the other app", call.Name)})
		}
		if slices.Contains(roles.CalledAs, call.Name) && slices.Contains(call.Services, roles.WebService) {
			found = append(found, Violation{Service: roles.WebService, Rule: RuleLinkName,
				Message: fmt.Sprintf("another app calls this service %q, so its own link %q could lead back to itself", call.Name, call.Name)})
		}
	}
	for _, name := range roles.CalledAs {
		if service, ok := others[name]; ok {
			found = append(found, Violation{Service: service, Rule: RuleLinkName,
				Message: fmt.Sprintf("another app calls the public service %q, the name of this service; while this service is stopped, the name would lead to the public service", name)})
		}
	}
	return found
}

// isLinkNetwork reports whether name is, or may be taken for, a network of
// a link.
func isLinkNetwork(name string) bool { return strings.HasPrefix(name, LinkNetworkPrefix) }
