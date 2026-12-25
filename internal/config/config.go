package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	CurrentVersion = 1
	ModeSmartHome  = "smart-home"
	ModeAllowlist  = "allowlist"

	ConflictBackup    = "backup"
	ConflictOverwrite = "overwrite"
	ConflictSkip      = "skip"

	TargetLocal  = "local"
	TargetSMB    = "smb"
	TargetGDrive = "gdrive"
	TargetRclone = "rclone"

	ProfileFull       = "full"
	ProfileEssentials = "essentials"
	ProfileCustom     = "custom"
)

var targetNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]*$`)

var ignoredTopLevelDotfiles = map[string]bool{
	".Xauthority":               true,
	".ICEauthority":             true,
	".bash_history":             true,
	".zsh_history":              true,
	".lesshst":                  true,
	".python_history":           true,
	".viminfo":                  true,
	".sudo_as_admin_successful": true,
	".wget-hsts":                true,
	".esd_auth":                 true,
	".xsession-errors":          true,
	".xsession-errors.old":      true,
}

var essentialsRelativeDirs = []string{
	".config",
	".ssh",
	".gnupg",
	".local/share/keyrings",
	".local/share/flatpak/overrides",
	".var/app",
	".local/share/gnome-shell/extensions",
	".local/bin",
	".local/share/applications",
	"Documents",
}

// Config holds the user configuration stored in lur.yaml.
type Config struct {
	Version       int                     `yaml:"version"`
	DefaultTarget string                  `yaml:"default_target,omitempty"`
	Targets       map[string]TargetConfig `yaml:"targets,omitempty"`
	Repository    RepositoryConfig        `yaml:"repository,omitempty"`
	Backup        BackupConfig            `yaml:"backup"`
	Retention     RetentionConfig         `yaml:"retention"`
	Restore       RestoreConfig           `yaml:"restore"`
	Schedule      ScheduleConfig          `yaml:"schedule"`
	Update        UpdateConfig            `yaml:"update,omitempty"`
	Performance   PerformanceConfig       `yaml:"performance,omitempty"`
}

// PerformanceConfig tunes Restic/Rclone compression, concurrency, pack size, and connections.
type PerformanceConfig struct {
	Compression     string `yaml:"compression,omitempty"`
	ReadConcurrency int    `yaml:"read_concurrency,omitempty"`
	PackSizeMiB     int    `yaml:"pack_size_mib,omitempty"`
	Connections     int    `yaml:"connections,omitempty"`
}

// TargetConfig describes a named backup destination and its data profile.
type TargetConfig struct {
	Type            string             `yaml:"type"`
	Profile         string             `yaml:"profile,omitempty"`
	Enabled         *bool              `yaml:"enabled,omitempty"`
	URI             string             `yaml:"uri,omitempty"`
	SMB             *SMBConfig         `yaml:"smb,omitempty"`
	GDrive          *GDriveConfig      `yaml:"gdrive,omitempty"`
	Rclone          *RcloneConfig      `yaml:"rclone,omitempty"`
	PasswordCommand string             `yaml:"password_command,omitempty"`
	PasswordFile    string             `yaml:"password_file,omitempty"`
	EnvFile         string             `yaml:"env_file,omitempty"`
	Include         []string           `yaml:"include,omitempty"`
	Exclude         []string           `yaml:"exclude,omitempty"`
	Performance     *PerformanceConfig `yaml:"performance,omitempty"`
}

// IsEnabled returns true if the target is enabled (nil defaults to true).
func (t TargetConfig) IsEnabled() bool {
	return t.Enabled == nil || *t.Enabled
}

// EffectiveProfile returns the target's profile or the default for its type.
func (t TargetConfig) EffectiveProfile() string {
	if t.Profile != "" {
		return t.Profile
	}
	return DefaultProfileForType(t.Type)
}

// DefaultProfileForType returns essentials for gdrive and full for all other target types.
func DefaultProfileForType(targetType string) string {
	if targetType == TargetGDrive {
		return ProfileEssentials
	}
	return ProfileFull
}

// SMBConfig holds rootless rclone SMB share settings (passwords are never stored here).
type SMBConfig struct {
	Host            string `yaml:"host"`
	Port            int    `yaml:"port,omitempty"`
	Share           string `yaml:"share"`
	Path            string `yaml:"path,omitempty"`
	User            string `yaml:"user,omitempty"`
	Domain          string `yaml:"domain,omitempty"`
	PasswordCommand string `yaml:"password_command,omitempty"`
	PasswordFile    string `yaml:"password_file,omitempty"`
}

// GDriveConfig holds Google Drive rclone target settings.
type GDriveConfig struct {
	RemoteName            string `yaml:"remote_name,omitempty"`
	Path                  string `yaml:"path,omitempty"`
	TPSLimit              int    `yaml:"tps_limit,omitempty"`
	UseSystemRcloneConfig bool   `yaml:"use_system_rclone_config,omitempty"`
	RcloneConfigPath      string `yaml:"rclone_config_path,omitempty"`
}

// RcloneConfig holds generic rclone remote settings.
type RcloneConfig struct {
	RemoteName string `yaml:"remote_name"`
	Path       string `yaml:"path,omitempty"`
	TPSLimit   int    `yaml:"tps_limit,omitempty"`
	ConfigPath string `yaml:"config_path,omitempty"`
}

// NamedTarget pairs a target name with its normalized TargetConfig.
type NamedTarget struct {
	Name   string
	Target TargetConfig
}

// RepositoryConfig defines the legacy single Restic repository and credential sources.
type RepositoryConfig struct {
	URI             string `yaml:"uri,omitempty"`
	PasswordCommand string `yaml:"password_command,omitempty"`
	PasswordFile    string `yaml:"password_file,omitempty"`
	EnvFile         string `yaml:"env_file,omitempty"`
}

// BackupConfig defines what modules and user paths are captured.
type BackupConfig struct {
	Mode                string        `yaml:"mode"`
	Include             []string      `yaml:"include,omitempty"`
	Exclude             []string      `yaml:"exclude,omitempty"`
	ExcludeDevArtifacts bool          `yaml:"exclude_dev_artifacts"`
	ExcludeCaches       bool          `yaml:"exclude_caches"`
	Modules             ModulesConfig `yaml:"modules"`
}

// ModulesConfig toggles individual capture/restore modules.
type ModulesConfig struct {
	Packages    bool `yaml:"packages"`
	Flatpak     bool `yaml:"flatpak"`
	Desktop     bool `yaml:"desktop"`
	SystemdUser bool `yaml:"systemd_user"`
	Files       bool `yaml:"files"`
}

// RetentionConfig controls automatic restic forget/prune policies.
type RetentionConfig struct {
	Enabled     bool `yaml:"enabled"`
	KeepDaily   int  `yaml:"keep_daily"`
	KeepWeekly  int  `yaml:"keep_weekly"`
	KeepMonthly int  `yaml:"keep_monthly"`
	Prune       bool `yaml:"prune"`
}

// RestoreConfig controls restore behavior.
type RestoreConfig struct {
	ConflictStrategy string `yaml:"conflict_strategy"`
}

// ScheduleConfig controls systemd --user timer generation.
type ScheduleConfig struct {
	OnCalendar      string `yaml:"on_calendar"`
	RandomizedDelay string `yaml:"randomized_delay"`
	NotifyOnFailure bool   `yaml:"notify_on_failure"`
}

// UpdateConfig controls self-update and optional systemd --user auto-update timer.
type UpdateConfig struct {
	ReleaseURL      string `yaml:"release_url,omitempty"`
	Auto            bool   `yaml:"auto,omitempty"`
	OnCalendar      string `yaml:"on_calendar,omitempty"`
	RandomizedDelay string `yaml:"randomized_delay,omitempty"`
}

// DefaultReleaseURL is the official GitHub Releases download base URL for lur.
// Forks can override this at build time via -ldflags or at runtime via update.release_url / LUR_RELEASE_URL.
var DefaultReleaseURL = "https://github.com/lnxgrm/lur/releases/latest/download"

// ResolveReleaseURL returns the release base URL using precedence:
// flagOverride -> LUR_RELEASE_URL -> cfg.Update.ReleaseURL -> DefaultReleaseURL.
func ResolveReleaseURL(cfg *Config, flagOverride string) string {
	if u := strings.TrimSpace(flagOverride); u != "" {
		return u
	}
	if u := strings.TrimSpace(os.Getenv("LUR_RELEASE_URL")); u != "" {
		return u
	}
	if cfg != nil {
		if u := strings.TrimSpace(cfg.Update.ReleaseURL); u != "" {
			return u
		}
	}
	return DefaultReleaseURL
}

// DefaultConfig returns a sensible default configuration.
func DefaultConfig(repoURI string) *Config {
	return &Config{
		Version: CurrentVersion,
		Repository: RepositoryConfig{
			URI: repoURI,
		},
		Backup: BackupConfig{
			Mode:                ModeSmartHome,
			ExcludeDevArtifacts: true,
			ExcludeCaches:       true,
			Modules: ModulesConfig{
				Packages:    true,
				Flatpak:     true,
				Desktop:     true,
				SystemdUser: true,
				Files:       true,
			},
		},
		Retention: RetentionConfig{
			Enabled:     true,
			KeepDaily:   7,
			KeepWeekly:  4,
			KeepMonthly: 6,
			Prune:       true,
		},
		Restore: RestoreConfig{
			ConflictStrategy: ConflictBackup,
		},
		Schedule: ScheduleConfig{
			OnCalendar:      "daily",
			RandomizedDelay: "30m",
			NotifyOnFailure: true,
		},
		Update: UpdateConfig{
			OnCalendar:      "weekly",
			RandomizedDelay: "1h",
		},
	}
}

// DefaultConfigPath resolves $XDG_CONFIG_HOME/lur/lur.yaml or ~/.config/lur/lur.yaml.
func DefaultConfigPath() (string, error) {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "lur", "lur.yaml"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "lur", "lur.yaml"), nil
}

// Load reads and validates a Config from disk.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}
	cfg := DefaultConfig("")
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config %s: %w", path, err)
	}
	return cfg, nil
}

// Save writes Config to disk, creating parent directories if needed.
func Save(path string, cfg *Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("write config %s: %w", path, err)
	}
	return nil
}

// ValidateTargetName ensures target names are safe identifiers for CLI flags and systemd unit names.
func ValidateTargetName(name string) error {
	if !targetNamePattern.MatchString(name) {
		return fmt.Errorf("invalid target name %q (allowed: letters, digits, '-' and '_', starting with letter/digit)", name)
	}
	return nil
}

// Validate checks configuration invariants.
func (c *Config) Validate() error {
	if c.Version == 0 {
		c.Version = CurrentVersion
	}
	if c.Version != CurrentVersion {
		return fmt.Errorf("unsupported config version %d (expected %d)", c.Version, CurrentVersion)
	}
	switch c.Backup.Mode {
	case "":
		c.Backup.Mode = ModeSmartHome
	case ModeSmartHome, ModeAllowlist:
	default:
		return fmt.Errorf("unsupported backup.mode %q (expected %q or %q)", c.Backup.Mode, ModeSmartHome, ModeAllowlist)
	}
	if c.Backup.Mode == ModeAllowlist && len(c.Backup.Include) == 0 && c.Backup.Modules.Files && len(c.Targets) == 0 {
		return errors.New("backup.mode=allowlist with modules.files=true requires at least one path in backup.include")
	}
	switch c.Restore.ConflictStrategy {
	case "":
		c.Restore.ConflictStrategy = ConflictBackup
	case ConflictBackup, ConflictOverwrite, ConflictSkip:
	default:
		return fmt.Errorf("unsupported restore.conflict_strategy %q", c.Restore.ConflictStrategy)
	}
	if c.Retention.KeepDaily < 0 || c.Retention.KeepWeekly < 0 || c.Retention.KeepMonthly < 0 {
		return errors.New("retention keep_* values must be non-negative")
	}
	if err := validatePerformanceConfig("performance", c.Performance); err != nil {
		return err
	}

	for name, t := range c.Targets {
		if err := ValidateTargetName(name); err != nil {
			return err
		}
		if err := validateTarget(name, t); err != nil {
			return err
		}
	}
	if c.DefaultTarget != "" && len(c.Targets) > 0 {
		if _, ok := c.Targets[c.DefaultTarget]; !ok {
			return fmt.Errorf("default_target %q does not exist in targets", c.DefaultTarget)
		}
	}
	return nil
}

func validateTarget(name string, t TargetConfig) error {
	typ := t.Type
	if typ == "" {
		typ = TargetLocal
	}
	switch typ {
	case TargetLocal:
		if strings.TrimSpace(t.URI) == "" {
			return fmt.Errorf("target %q (type=local) requires uri", name)
		}
	case TargetSMB:
		if t.SMB == nil || strings.TrimSpace(t.SMB.Host) == "" || strings.TrimSpace(t.SMB.Share) == "" {
			return fmt.Errorf("target %q (type=smb) requires smb.host and smb.share", name)
		}
	case TargetGDrive:
		if t.GDrive == nil {
			return fmt.Errorf("target %q (type=gdrive) requires gdrive configuration", name)
		}
		if t.GDrive.UseSystemRcloneConfig && strings.TrimSpace(t.GDrive.RemoteName) == "" {
			return fmt.Errorf("target %q (type=gdrive) with use_system_rclone_config requires gdrive.remote_name", name)
		}
	case TargetRclone:
		if t.Rclone == nil || strings.TrimSpace(t.Rclone.RemoteName) == "" {
			return fmt.Errorf("target %q (type=rclone) requires rclone.remote_name", name)
		}
	default:
		return fmt.Errorf("target %q has unsupported type %q", name, t.Type)
	}

	switch t.Profile {
	case "", ProfileFull, ProfileEssentials, ProfileCustom:
	default:
		return fmt.Errorf("target %q has unsupported profile %q (expected full, essentials, or custom)", name, t.Profile)
	}
	if t.Profile == ProfileCustom && len(t.Include) == 0 {
		return fmt.Errorf("target %q with profile=custom requires at least one path in include", name)
	}
	if t.Performance != nil {
		if err := validatePerformanceConfig(fmt.Sprintf("targets.%s.performance", name), *t.Performance); err != nil {
			return err
		}
	}
	return nil
}

func validatePerformanceConfig(scope string, p PerformanceConfig) error {
	switch strings.ToLower(strings.TrimSpace(p.Compression)) {
	case "", "auto", "fastest", "better", "max", "off":
	default:
		return fmt.Errorf("%s.compression %q invalid (expected auto, fastest, better, max, or off)", scope, p.Compression)
	}
	if p.ReadConcurrency < 0 {
		return fmt.Errorf("%s.read_concurrency must be >= 0", scope)
	}
	if p.Connections < 0 {
		return fmt.Errorf("%s.connections must be >= 0", scope)
	}
	if p.PackSizeMiB != 0 && (p.PackSizeMiB < 4 || p.PackSizeMiB > 128) {
		return fmt.Errorf("%s.pack_size_mib must be between 4 and 128 (or 0 for default)", scope)
	}
	return nil
}

// ResolvePerformance resolves effective performance settings with precedence:
// target.Performance -> cfg.Performance -> target-type defaults.
func ResolvePerformance(cfg *Config, target TargetConfig) PerformanceConfig {
	typ := target.Type
	if typ == "" {
		typ = TargetLocal
	}

	eff := PerformanceConfig{
		Compression:     "auto",
		ReadConcurrency: 4,
		PackSizeMiB:     16,
		Connections:     0,
	}
	switch typ {
	case TargetSMB:
		eff.PackSizeMiB = 32
		eff.Connections = 12
	case TargetGDrive:
		eff.Compression = "max"
		eff.PackSizeMiB = 32
		eff.Connections = 8
	case TargetRclone:
		eff.PackSizeMiB = 32
		eff.Connections = 8
	}

	apply := func(o PerformanceConfig) {
		if c := strings.ToLower(strings.TrimSpace(o.Compression)); c != "" {
			eff.Compression = c
		}
		if o.ReadConcurrency > 0 {
			eff.ReadConcurrency = o.ReadConcurrency
		}
		if o.PackSizeMiB > 0 {
			eff.PackSizeMiB = o.PackSizeMiB
		}
		if o.Connections > 0 {
			eff.Connections = o.Connections
		}
	}
	if cfg != nil {
		apply(cfg.Performance)
	}
	if target.Performance != nil {
		apply(*target.Performance)
	}
	return eff
}

// EffectiveTargets returns sorted normalized targets, synthesizing a "default" target
// from legacy repository config when targets: is empty.
func (c *Config) EffectiveTargets() []NamedTarget {
	if len(c.Targets) > 0 {
		names := make([]string, 0, len(c.Targets))
		for k := range c.Targets {
			names = append(names, k)
		}
		sort.Strings(names)
		out := make([]NamedTarget, 0, len(names))
		for _, name := range names {
			t := c.Targets[name]
			if t.Type == "" {
				t.Type = TargetLocal
			}
			if t.Profile == "" {
				t.Profile = DefaultProfileForType(t.Type)
			}
			out = append(out, NamedTarget{Name: name, Target: t})
		}
		return out
	}

	if strings.TrimSpace(c.Repository.URI) != "" {
		prof := ProfileFull
		if c.Backup.Mode == ModeAllowlist {
			prof = ProfileCustom
		}
		return []NamedTarget{
			{
				Name: "default",
				Target: TargetConfig{
					Type:            TargetLocal,
					Profile:         prof,
					URI:             c.Repository.URI,
					PasswordCommand: c.Repository.PasswordCommand,
					PasswordFile:    c.Repository.PasswordFile,
					EnvFile:         c.Repository.EnvFile,
					Include:         c.Backup.Include,
				},
			},
		}
	}
	return nil
}

// ResolveBackupTargets returns either the named target or all enabled targets.
func (c *Config) ResolveBackupTargets(targetName string) ([]NamedTarget, error) {
	eff := c.EffectiveTargets()
	if targetName != "" {
		for _, nt := range eff {
			if nt.Name == targetName {
				return []NamedTarget{nt}, nil
			}
		}
		return nil, fmt.Errorf("target %q not found in config", targetName)
	}

	var enabled []NamedTarget
	for _, nt := range eff {
		if nt.Target.IsEnabled() {
			enabled = append(enabled, nt)
		}
	}
	if len(enabled) == 0 {
		return nil, errors.New("no enabled backup targets configured")
	}
	return enabled, nil
}

// ResolveSingleTarget selects one target for restore/list/inspect/test.
func (c *Config) ResolveSingleTarget(targetName string) (NamedTarget, error) {
	eff := c.EffectiveTargets()
	if len(eff) == 0 {
		return NamedTarget{}, errors.New("no backup targets configured")
	}
	if targetName != "" {
		for _, nt := range eff {
			if nt.Name == targetName {
				return nt, nil
			}
		}
		return NamedTarget{}, fmt.Errorf("target %q not found in config", targetName)
	}
	if c.DefaultTarget != "" {
		for _, nt := range eff {
			if nt.Name == c.DefaultTarget {
				return nt, nil
			}
		}
		return NamedTarget{}, fmt.Errorf("default_target %q not found in config", c.DefaultTarget)
	}
	if len(eff) == 1 {
		return eff[0], nil
	}
	var names []string
	for _, nt := range eff {
		names = append(names, nt.Name)
	}
	return NamedTarget{}, fmt.Errorf("multiple targets configured (%s); specify --target <name> or set default_target", strings.Join(names, ", "))
}

// DefaultExcludes returns curated Smart-Full-Home exclude patterns relative to $HOME.
func DefaultExcludes(homeDir string, includeDevArtifacts bool) []string {
	relPatterns := []string{
		".cache/**",
		".local/share/Trash/**",
		".local/share/containers/**",
		".local/share/libvirt/**",
		".local/share/gnome-boxes/**",
		".local/share/Steam/steamapps/**",
		".var/app/*/cache/**",
		".var/app/*/config/*/Cache/**",
		".var/app/*/config/*/Code Cache/**",
		".var/app/*/config/*/GPUCache/**",
		".var/app/*/config/*/CachedData/**",
		".var/app/*/config/*/Service Worker/**",
		".var/app/*/config/*/Crashpad/**",
		".mozilla/firefox/*/storage/default/**",
		".mozilla/firefox/*/cache2/**",
		".config/*/Cache/**",
		".config/*/Code Cache/**",
		".config/*/GPUCache/**",
		".config/*/DawnCache/**",
		".config/*/DawnGraphiteCache/**",
		".config/*/DawnWebGPUCache/**",
		".config/*/CachedData/**",
		".config/*/CachedExtensionVSIXs/**",
		".config/*/Service Worker/**",
		".config/*/Crashpad/**",
		".config/google-chrome/*/Cache/**",
		".config/google-chrome/*/Code Cache/**",
		".config/google-chrome/*/GPUCache/**",
		".config/google-chrome/*/Service Worker/**",
		".config/google-chrome/Crashpad/**",
		".config/google-chrome/BrowserMetrics/**",
		".config/google-chrome/ShaderCache/**",
		".config/chromium/*/Cache/**",
		".config/chromium/*/Code Cache/**",
		".config/chromium/*/GPUCache/**",
		".config/chromium/*/Service Worker/**",
		".config/Code/Cache/**",
		".config/VSCodium/Cache/**",
		".lur-backup/**",
		".cache/lur/**",
	}

	out := make([]string, 0, len(relPatterns)+5)
	for _, p := range relPatterns {
		if homeDir != "" {
			out = append(out, filepath.Join(homeDir, p))
		} else {
			out = append(out, p)
		}
	}
	if includeDevArtifacts {
		out = append(out,
			"**/node_modules",
			"**/.venv",
			"**/__pycache__",
			"**/target/debug",
			"**/target/release",
		)
	}
	return out
}

// BuildExcludePatterns builds the global exclude list for restic (legacy signature kept for compatibility).
func BuildExcludePatterns(homeDir string, cfg *Config) []string {
	return BuildTargetExcludePatterns(homeDir, cfg, TargetConfig{Profile: ProfileFull})
}

// BuildTargetExcludePatterns builds the full exclude list for a specific target and profile.
func BuildTargetExcludePatterns(homeDir string, cfg *Config, target TargetConfig) []string {
	var patterns []string
	prof := target.EffectiveProfile()
	if prof == ProfileFull || prof == ProfileEssentials {
		patterns = append(patterns, DefaultExcludes(homeDir, cfg.Backup.ExcludeDevArtifacts)...)
	}

	appendPatterns := func(list []string) {
		for _, p := range list {
			if p == "" {
				continue
			}
			if filepath.IsAbs(p) || homeDir == "" || (len(p) > 2 && p[:2] == "**") {
				patterns = append(patterns, p)
			} else {
				patterns = append(patterns, filepath.Join(homeDir, p))
			}
		}
	}
	appendPatterns(cfg.Backup.Exclude)
	appendPatterns(target.Exclude)
	return patterns
}

// ResolveIncludePaths resolves legacy include paths (backward-compatible helper).
func ResolveIncludePaths(homeDir string, cfg *Config, manifestDir string) []string {
	prof := ProfileFull
	if cfg.Backup.Mode == ModeAllowlist {
		prof = ProfileCustom
	}
	return ResolveTargetBackupPaths(homeDir, cfg, TargetConfig{
		Profile: prof,
		Include: cfg.Backup.Include,
	}, manifestDir)
}

// ResolveTargetBackupPaths computes the paths to back up for a target according to its profile.
func ResolveTargetBackupPaths(homeDir string, cfg *Config, target TargetConfig, manifestDir string) []string {
	var paths []string
	seen := make(map[string]bool)
	add := func(p string) {
		clean := filepath.Clean(p)
		if clean == "" || seen[clean] {
			return
		}
		seen[clean] = true
		paths = append(paths, clean)
	}
	resolveRel := func(p string) string {
		if filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(homeDir, p)
	}

	if cfg.Backup.Modules.Files {
		switch target.EffectiveProfile() {
		case ProfileFull:
			if cfg.Backup.Mode == ModeAllowlist && len(target.Include) == 0 && len(cfg.Backup.Include) > 0 {
				for _, inc := range cfg.Backup.Include {
					if inc != "" {
						add(resolveRel(inc))
					}
				}
			} else {
				add(homeDir)
				for _, inc := range target.Include {
					if inc != "" {
						add(resolveRel(inc))
					}
				}
			}
		case ProfileEssentials:
			// Top-level dotfiles in $HOME (regular files/symlinks, excluding volatile history/X auth files)
			if entries, err := os.ReadDir(homeDir); err == nil {
				for _, e := range entries {
					name := e.Name()
					if !strings.HasPrefix(name, ".") || ignoredTopLevelDotfiles[name] {
						continue
					}
					if e.IsDir() {
						continue
					}
					add(filepath.Join(homeDir, name))
				}
			}
			for _, rel := range essentialsRelativeDirs {
				p := filepath.Join(homeDir, rel)
				if _, err := os.Lstat(p); err == nil {
					add(p)
				}
			}
			for _, inc := range target.Include {
				if inc == "" {
					continue
				}
				p := resolveRel(inc)
				if _, err := os.Lstat(p); err == nil {
					add(p)
				}
			}
		case ProfileCustom:
			includes := target.Include
			if len(includes) == 0 {
				includes = cfg.Backup.Include
			}
			for _, inc := range includes {
				if inc != "" {
					add(resolveRel(inc))
				}
			}
		}
	}

	if manifestDir != "" {
		add(manifestDir)
	}
	sort.Strings(paths)
	return paths
}
