package manifest

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// StagingSubdir is the relative path inside $HOME where manifest artifacts are staged.
const StagingSubdir = ".local/share/lur/manifest"

// DefaultStagingDir returns <homeDir>/.local/share/lur/manifest.
func DefaultStagingDir(homeDir string) string {
	return filepath.Join(homeDir, StagingSubdir)
}

// RepoFileArtifact represents a custom .repo file to stage alongside manifest.yaml.
type RepoFileArtifact struct {
	Filename string
	Content  []byte
}

// StageArtifacts collects optional auxiliary files produced during capture.
type StageArtifacts struct {
	DconfDump []byte
	RepoFiles []RepoFileArtifact
}

// WriteStaging atomically writes manifest.yaml and auxiliary files to stagingDir.
func WriteStaging(stagingDir string, m *Manifest, artifacts StageArtifacts) error {
	if m == nil {
		return fmt.Errorf("manifest is nil")
	}
	if m.SchemaVersion == 0 {
		m.SchemaVersion = SchemaVersion
	}

	parent := filepath.Dir(stagingDir)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return fmt.Errorf("create staging parent dir: %w", err)
	}
	if err := os.Chmod(parent, 0o700); err != nil {
		return fmt.Errorf("secure staging parent dir permissions: %w", err)
	}

	tmpDir, err := os.MkdirTemp(parent, ".lur-manifest-tmp-*")
	if err != nil {
		return fmt.Errorf("create temp staging dir: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tmpDir)
		}
	}()

	if len(artifacts.DconfDump) > 0 {
		if err := os.WriteFile(filepath.Join(tmpDir, DconfFile), artifacts.DconfDump, 0o600); err != nil {
			return fmt.Errorf("write staged %s: %w", DconfFile, err)
		}
	}

	if len(artifacts.RepoFiles) > 0 {
		reposDir := filepath.Join(tmpDir, ReposDirName)
		if err := os.MkdirAll(reposDir, 0o700); err != nil {
			return fmt.Errorf("create staged repos dir: %w", err)
		}
		for _, rf := range artifacts.RepoFiles {
			cleanName := filepath.Base(rf.Filename)
			if err := os.WriteFile(filepath.Join(reposDir, cleanName), rf.Content, 0o600); err != nil {
				return fmt.Errorf("write staged repo %s: %w", cleanName, err)
			}
		}
	}

	data, err := yaml.Marshal(m)
	if err != nil {
		return fmt.Errorf("marshal manifest: %w", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, ManifestFile), data, 0o600); err != nil {
		return fmt.Errorf("write staged %s: %w", ManifestFile, err)
	}

	if err := os.RemoveAll(stagingDir); err != nil {
		return fmt.Errorf("clear previous staging dir: %w", err)
	}
	if err := os.Rename(tmpDir, stagingDir); err != nil {
		return fmt.Errorf("commit staging dir: %w", err)
	}
	cleanup = false
	return nil
}

// ParseManifest decodes YAML bytes into a Manifest and validates schema version.
func ParseManifest(data []byte) (*Manifest, error) {
	var m Manifest
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parse manifest YAML: %w", err)
	}
	if m.SchemaVersion == 0 {
		m.SchemaVersion = SchemaVersion
	}
	if m.SchemaVersion != SchemaVersion {
		return nil, fmt.Errorf("unsupported manifest schema_version %d", m.SchemaVersion)
	}
	return &m, nil
}

// SHA256Hex returns the lowercase hex SHA-256 digest of data.
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
