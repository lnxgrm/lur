package manifest

import "time"

const (
	SchemaVersion = 1
	ManifestFile  = "manifest.yaml"
	DconfFile     = "dconf.ini"
	ReposDirName  = "repos"
)

// Manifest captures the declarative system, package, desktop, and service state.
type Manifest struct {
	SchemaVersion int                  `yaml:"schema_version"`
	CreatedAt     time.Time            `yaml:"created_at"`
	Hostname      string               `yaml:"hostname"`
	Username      string               `yaml:"username"`
	HomeDir       string               `yaml:"home_dir"`
	TargetName    string               `yaml:"target_name,omitempty"`
	Profile       string               `yaml:"profile,omitempty"`
	OS            OSInfo               `yaml:"os"`
	DesktopEnv    string               `yaml:"desktop_env,omitempty"`
	Packages      *PackageManifest     `yaml:"packages,omitempty"`
	Flatpak       *FlatpakManifest     `yaml:"flatpak,omitempty"`
	Desktop       *DesktopManifest     `yaml:"desktop,omitempty"`
	SystemdUser   *SystemdUserManifest `yaml:"systemd_user,omitempty"`
}

// OSInfo describes the source operating system from /etc/os-release.
type OSInfo struct {
	ID         string `yaml:"id"`
	VersionID  string `yaml:"version_id"`
	PrettyName string `yaml:"pretty_name"`
}

// PackageManifest holds system package manager state.
type PackageManifest struct {
	Provider      string          `yaml:"provider"`
	UserInstalled []string        `yaml:"user_installed,omitempty"`
	CoprRepos     []string        `yaml:"copr_repos,omitempty"`
	RPMFusion     RPMFusionConfig `yaml:"rpmfusion,omitempty"`
	CustomRepos   []CustomRepoRef `yaml:"custom_repos,omitempty"`
}

// RPMFusionConfig records whether RPM Fusion free/nonfree were enabled.
type RPMFusionConfig struct {
	Free    bool `yaml:"free"`
	NonFree bool `yaml:"nonfree"`
}

// CustomRepoRef references a third-party .repo file stored in staging repos/.
type CustomRepoRef struct {
	Filename string   `yaml:"filename"`
	RepoIDs  []string `yaml:"repo_ids,omitempty"`
	SHA256   string   `yaml:"sha256"`
}

// FlatpakManifest holds Flatpak remotes and installed applications.
type FlatpakManifest struct {
	Remotes []FlatpakRemote `yaml:"remotes,omitempty"`
	Apps    []FlatpakApp    `yaml:"apps,omitempty"`
}

// FlatpakRemote represents a configured Flatpak remote.
type FlatpakRemote struct {
	Name         string `yaml:"name"`
	URL          string `yaml:"url"`
	Installation string `yaml:"installation"`
	Filtered     bool   `yaml:"filtered,omitempty"`
	OCI          bool   `yaml:"oci,omitempty"`
}

// FlatpakApp represents an installed Flatpak application.
type FlatpakApp struct {
	ID           string `yaml:"id"`
	Origin       string `yaml:"origin"`
	Installation string `yaml:"installation"`
}

// DesktopManifest holds GNOME and/or KDE desktop metadata.
type DesktopManifest struct {
	GNOME *GNOMEManifest `yaml:"gnome,omitempty"`
	KDE   *KDEManifest   `yaml:"kde,omitempty"`
}

// GNOMEManifest captures dconf dump file reference and GNOME Shell extensions.
type GNOMEManifest struct {
	DconfFile         string   `yaml:"dconf_file,omitempty"`
	UserExtensions    []string `yaml:"user_extensions,omitempty"`
	EnabledExtensions []string `yaml:"enabled_extensions,omitempty"`
}

// KDEManifest captures detected KDE Plasma settings files.
type KDEManifest struct {
	Detected    bool     `yaml:"detected"`
	ConfigFiles []string `yaml:"config_files,omitempty"`
}

// SystemdUserManifest captures enabled user systemd units.
type SystemdUserManifest struct {
	EnabledUnits []string `yaml:"enabled_units,omitempty"`
}
