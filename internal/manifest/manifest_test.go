package manifest

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWriteStagingAndParseManifest(t *testing.T) {
	home := t.TempDir()
	stagingDir := DefaultStagingDir(home)

	repoBytes := []byte("[antigravity-rpm]\nname=Antigravity\n")
	m := &Manifest{
		SchemaVersion: SchemaVersion,
		CreatedAt:     time.Now().UTC().Truncate(time.Second),
		Hostname:      "workstation",
		Username:      "alice",
		HomeDir:       home,
		OS: OSInfo{
			ID:        "fedora",
			VersionID: "45",
		},
		Packages: &PackageManifest{
			Provider:      "dnf5",
			UserInstalled: []string{"git", "vim"},
			CustomRepos: []CustomRepoRef{
				{
					Filename: "antigravity.repo",
					RepoIDs:  []string{"antigravity-rpm"},
					SHA256:   SHA256Hex(repoBytes),
				},
			},
		},
	}

	artifacts := StageArtifacts{
		DconfDump: []byte("[org/gnome/desktop/interface]\ncolor-scheme='prefer-dark'\n"),
		RepoFiles: []RepoFileArtifact{
			{Filename: "antigravity.repo", Content: repoBytes},
		},
	}

	if err := WriteStaging(stagingDir, m, artifacts); err != nil {
		t.Fatalf("WriteStaging failed: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(stagingDir, ManifestFile))
	if err != nil {
		t.Fatalf("read staged manifest.yaml: %v", err)
	}
	parsed, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest failed: %v", err)
	}
	if parsed.OS.ID != "fedora" || len(parsed.Packages.UserInstalled) != 2 {
		t.Errorf("unexpected parsed manifest: %+v", parsed)
	}
	if _, err := os.Stat(filepath.Join(stagingDir, DconfFile)); err != nil {
		t.Errorf("expected staged dconf.ini: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stagingDir, ReposDirName, "antigravity.repo")); err != nil {
		t.Errorf("expected staged antigravity.repo: %v", err)
	}
}
