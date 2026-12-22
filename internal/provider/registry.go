package provider

import (
	"bufio"
	"context"
	"os"
	"strings"

	"github.com/lnxgrm/lur/internal/execx"
	"github.com/lnxgrm/lur/internal/manifest"
)

// DetectOS reads /etc/os-release (or the given path) into OSInfo.
func DetectOS() manifest.OSInfo {
	return ParseOSRelease("/etc/os-release")
}

// ParseOSRelease parses an os-release formatted file.
func ParseOSRelease(path string) manifest.OSInfo {
	f, err := os.Open(path)
	if err != nil {
		return manifest.OSInfo{ID: "linux"}
	}
	defer f.Close()

	var info manifest.OSInfo
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.Trim(v, `"'`)
		switch k {
		case "ID":
			info.ID = v
		case "VERSION_ID":
			info.VersionID = v
		case "PRETTY_NAME":
			info.PrettyName = v
		}
	}
	if info.ID == "" {
		info.ID = "linux"
	}
	return info
}

// DetectDesktopEnv returns the current desktop environment identifier.
func DetectDesktopEnv() string {
	if de := strings.TrimSpace(os.Getenv("XDG_CURRENT_DESKTOP")); de != "" {
		return de
	}
	if de := strings.TrimSpace(os.Getenv("XDG_SESSION_DESKTOP")); de != "" {
		return de
	}
	return ""
}

// Registry bundles all providers for a host environment.
type Registry struct {
	Packages    []PackageProvider
	Apps        []AppProvider
	Desktops    []DesktopProvider
	SystemdUser SystemdUserProvider
	PostHooks   []PostRestoreHook
}

// DefaultRegistry initializes the Fedora-first provider registry.
func DefaultRegistry(runner execx.Runner) *Registry {
	return &Registry{
		Packages: []PackageProvider{
			NewDNF5Provider(runner),
		},
		Apps: []AppProvider{
			NewFlatpakProvider(runner),
		},
		Desktops: []DesktopProvider{
			NewGNOMEProvider(runner),
			NewKDEProvider(runner),
		},
		SystemdUser: NewSystemdUserProvider(runner),
		PostHooks: []PostRestoreHook{
			NewSecretPermissionsHook(),
			NewSELinuxRestoreconHook(runner),
		},
	}
}

// ActivePackageProvider returns the first detected PackageProvider.
func (r *Registry) ActivePackageProvider(ctx context.Context) PackageProvider {
	for _, p := range r.Packages {
		if p.Detect(ctx) {
			return p
		}
	}
	return nil
}

// FindPackageProvider looks up a PackageProvider by ID.
func (r *Registry) FindPackageProvider(id string) PackageProvider {
	for _, p := range r.Packages {
		if p.ID() == id {
			return p
		}
	}
	return nil
}
