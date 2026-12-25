package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestSaveAndLoadConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "lur", "lur.yaml")

	cfg := DefaultConfig("/tmp/test-repo")
	cfg.Repository.PasswordCommand = "secret-tool lookup service lur"
	cfg.Backup.Exclude = []string{"Downloads/ISOs/**"}

	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if loaded.Repository.URI != "/tmp/test-repo" {
		t.Errorf("unexpected URI: %q", loaded.Repository.URI)
	}
	if loaded.Backup.Mode != ModeSmartHome {
		t.Errorf("unexpected mode: %q", loaded.Backup.Mode)
	}
	if !loaded.Backup.ExcludeCaches || !loaded.Backup.ExcludeDevArtifacts {
		t.Errorf("expected exclude_caches and exclude_dev_artifacts true")
	}
}

func TestValidateRejectsInvalidModeAndAllowlist(t *testing.T) {
	cfg := DefaultConfig("/tmp/repo")
	cfg.Backup.Mode = "unknown"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected error for invalid mode")
	}

	cfg.Backup.Mode = ModeAllowlist
	cfg.Backup.Include = nil
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected error for allowlist without include")
	}

	cfg.Backup.Include = []string{"Documents"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestBuildExcludeAndIncludePaths(t *testing.T) {
	home := "/home/tester"
	cfg := DefaultConfig("/tmp/repo")
	cfg.Backup.Exclude = []string{"Downloads/*.iso"}

	excludes := BuildExcludePatterns(home, cfg)
	if !slices.Contains(excludes, "/home/tester/.cache/**") {
		t.Errorf("expected .cache/** exclude, got %v", excludes)
	}
	if !slices.Contains(excludes, "**/node_modules") {
		t.Errorf("expected node_modules exclude, got %v", excludes)
	}
	if !slices.Contains(excludes, "/home/tester/Downloads/*.iso") {
		t.Errorf("expected custom exclude joined with home, got %v", excludes)
	}

	manifestDir := "/home/tester/.local/share/lur/manifest"
	includes := ResolveIncludePaths(home, cfg, manifestDir)
	if !slices.Contains(includes, home) || !slices.Contains(includes, manifestDir) {
		t.Errorf("unexpected includes: %v", includes)
	}
}

func TestMultiTargetConfigAndProfiles(t *testing.T) {
	home := t.TempDir()
	// Populate home with dotfiles, essential dirs, media, and ignored dotfiles
	for _, dir := range []string{".config", ".ssh", ".local/bin", "Documents", "Pictures", "Videos"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, ".bashrc"), []byte("rc"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".bash_history"), []byte("hist"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".Xauthority"), []byte("xauth"), 0o600); err != nil {
		t.Fatal(err)
	}

	disabled := false
	cfg := DefaultConfig("")
	cfg.DefaultTarget = "nas"
	cfg.Targets = map[string]TargetConfig{
		"nas": {
			Type: TargetSMB,
			SMB:  &SMBConfig{Host: "nas.local", Share: "backups", User: "alice"},
		},
		"gdrive": {
			Type:   TargetGDrive,
			GDrive: &GDriveConfig{Path: "Backups/lur"},
		},
		"offline": {
			Type:    TargetLocal,
			URI:     "/mnt/usb/repo",
			Enabled: &disabled,
		},
	}

	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate failed: %v", err)
	}

	backupTargets, err := cfg.ResolveBackupTargets("")
	if err != nil {
		t.Fatalf("ResolveBackupTargets failed: %v", err)
	}
	if len(backupTargets) != 2 {
		t.Fatalf("expected 2 enabled targets, got %d", len(backupTargets))
	}

	single, err := cfg.ResolveSingleTarget("")
	if err != nil || single.Name != "nas" {
		t.Fatalf("expected default target 'nas', got %+v err=%v", single, err)
	}

	manifestDir := filepath.Join(home, ".local/share/lur/manifest")

	// Essentials profile for gdrive must include .bashrc, .config, .ssh, .local/bin, Documents,
	// but MUST NOT include Pictures, Videos, .bash_history, or .Xauthority.
	gdTarget, _ := cfg.ResolveSingleTarget("gdrive")
	if gdTarget.Target.EffectiveProfile() != ProfileEssentials {
		t.Fatalf("expected gdrive default profile essentials, got %q", gdTarget.Target.EffectiveProfile())
	}
	gdPaths := ResolveTargetBackupPaths(home, cfg, gdTarget.Target, manifestDir)
	for _, want := range []string{
		filepath.Join(home, ".bashrc"),
		filepath.Join(home, ".config"),
		filepath.Join(home, ".ssh"),
		filepath.Join(home, ".local/bin"),
		filepath.Join(home, "Documents"),
		manifestDir,
	} {
		if !slices.Contains(gdPaths, want) {
			t.Errorf("essentials profile missing %s (got %v)", want, gdPaths)
		}
	}
	for _, forbid := range []string{
		home,
		filepath.Join(home, "Pictures"),
		filepath.Join(home, "Videos"),
		filepath.Join(home, ".bash_history"),
		filepath.Join(home, ".Xauthority"),
	} {
		if slices.Contains(gdPaths, forbid) {
			t.Errorf("essentials profile must not contain %s", forbid)
		}
	}

	// Full profile for nas includes homeDir
	nasPaths := ResolveTargetBackupPaths(home, cfg, single.Target, manifestDir)
	if !slices.Contains(nasPaths, home) {
		t.Errorf("full profile should include homeDir, got %v", nasPaths)
	}
}

func TestResolvePerformanceDefaultsOverridesAndExcludes(t *testing.T) {
	cfg := DefaultConfig("")
	cfg.Performance = PerformanceConfig{ReadConcurrency: 8}

	smb := TargetConfig{Type: TargetSMB, SMB: &SMBConfig{Host: "nas", Share: "bak"}}
	effSMB := ResolvePerformance(cfg, smb)
	if effSMB.Compression != "auto" || effSMB.ReadConcurrency != 8 || effSMB.PackSizeMiB != 32 || effSMB.Connections != 12 {
		t.Errorf("unexpected SMB performance config: %+v", effSMB)
	}

	gd := TargetConfig{
		Type:        TargetGDrive,
		GDrive:      &GDriveConfig{Path: "Backups/lur"},
		Performance: &PerformanceConfig{PackSizeMiB: 64},
	}
	effGD := ResolvePerformance(cfg, gd)
	if effGD.Compression != "max" || effGD.ReadConcurrency != 8 || effGD.PackSizeMiB != 64 || effGD.Connections != 8 {
		t.Errorf("unexpected GDrive performance config: %+v", effGD)
	}

	local := TargetConfig{Type: TargetLocal, URI: "/tmp/repo"}
	effLocal := ResolvePerformance(nil, local)
	if effLocal.Compression != "auto" || effLocal.ReadConcurrency != 4 || effLocal.PackSizeMiB != 16 || effLocal.Connections != 0 {
		t.Errorf("unexpected Local default performance config: %+v", effLocal)
	}

	cfgBad := DefaultConfig("/tmp/repo")
	cfgBad.Performance.Compression = "turbo"
	if err := cfgBad.Validate(); err == nil {
		t.Fatal("expected error for invalid compression mode")
	}
	cfgBad.Performance = PerformanceConfig{PackSizeMiB: 256}
	if err := cfgBad.Validate(); err == nil {
		t.Fatal("expected error for out-of-range pack_size_mib")
	}

	excludes := DefaultExcludes("/home/tester", true)
	for _, want := range []string{
		"/home/tester/.config/*/Code Cache/**",
		"/home/tester/.config/*/CachedData/**",
		"/home/tester/.var/app/*/config/*/Cache/**",
		"/home/tester/.mozilla/firefox/*/cache2/**",
	} {
		if !slices.Contains(excludes, want) {
			t.Errorf("missing expected cache exclude %q", want)
		}
	}
}
