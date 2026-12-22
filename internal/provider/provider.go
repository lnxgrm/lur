package provider

import (
	"context"
	"io"

	"github.com/lnxgrm/lur/internal/manifest"
)

// PackageDelta summarizes what needs to be restored for system packages & repos.
type PackageDelta struct {
	InstallRPMFusionFree    bool
	InstallRPMFusionNonFree bool
	MissingCoprRepos        []string
	MissingCustomRepos      []manifest.CustomRepoRef
	MissingPackages         []string
}

// PackageProvider captures and restores distribution-native packages & repos.
type PackageProvider interface {
	ID() string
	Detect(ctx context.Context) bool
	Capture(ctx context.Context) (*manifest.PackageManifest, []manifest.RepoFileArtifact, error)
	PlanRestore(ctx context.Context, src *manifest.PackageManifest) (PackageDelta, error)
	ApplyRestore(ctx context.Context, delta PackageDelta, repoFiles map[string][]byte) []string
}

// FlatpakDelta summarizes Flatpak remotes & apps missing on the target system.
type FlatpakDelta struct {
	MissingRemotes []manifest.FlatpakRemote
	UnfilterNames  []manifest.FlatpakRemote
	MissingApps    []manifest.FlatpakApp
}

// AppProvider captures and restores cross-distro app ecosystems (e.g., Flatpak).
type AppProvider interface {
	ID() string
	Detect(ctx context.Context) bool
	Capture(ctx context.Context) (*manifest.FlatpakManifest, error)
	PlanRestore(ctx context.Context, src *manifest.FlatpakManifest) (FlatpakDelta, error)
	ApplyRestore(ctx context.Context, delta FlatpakDelta) []string
}

// DesktopProvider captures and restores desktop environment configuration.
type DesktopProvider interface {
	ID() string
	Detect(ctx context.Context, homeDir string) bool
	Capture(ctx context.Context, homeDir string, dst *manifest.DesktopManifest) ([]byte, error)
	ApplyRestore(ctx context.Context, homeDir string, src *manifest.DesktopManifest, dconfData []byte) []string
}

// SystemdUserProvider captures and restores enabled systemd --user units.
type SystemdUserProvider interface {
	Detect(ctx context.Context) bool
	Capture(ctx context.Context, homeDir string) (*manifest.SystemdUserManifest, error)
	ApplyRestore(ctx context.Context, homeDir string, src *manifest.SystemdUserManifest) []string
}

// OutputConfigurable allows providers to stream live command output when requested.
type OutputConfigurable interface {
	SetOutput(stdout, stderr io.Writer)
}

// PostRestoreHook runs safety & permission adjustments after files are restored.
type PostRestoreHook interface {
	Name() string
	Run(ctx context.Context, homeDir string) []string
}
