package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/lnxgrm/lur/internal/execx"
)

// ReleaseManifest describes latest.json hosted on any HTTP(S) static file server.
type ReleaseManifest struct {
	Version     string                  `json:"version"`
	PublishedAt string                  `json:"published_at,omitempty"`
	Assets      map[string]ReleaseAsset `json:"assets"`
}

// ReleaseAsset describes a single downloadable binary and its expected SHA-256 digest.
type ReleaseAsset struct {
	Filename string `json:"filename"`
	URL      string `json:"url"`
	SHA256   string `json:"sha256"`
}

// CheckResult captures the outcome of checking a release manifest against currentVersion.
type CheckResult struct {
	CurrentVersion  string
	LatestVersion   string
	Platform        string
	Asset           ReleaseAsset
	DownloadURL     string
	UpdateAvailable bool
}

// DefaultHTTPClient returns an HTTP client with sensible timeouts.
func DefaultHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &http.Client{Timeout: timeout}
}

// CurrentPlatform returns "<GOOS>/<GOARCH>", e.g. "linux/amd64".
func CurrentPlatform() string {
	return runtime.GOOS + "/" + runtime.GOARCH
}

// Check fetches latest.json from baseURL and compares its version against currentVersion.
func Check(ctx context.Context, client *http.Client, baseURL, currentVersion, platform string) (CheckResult, error) {
	if client == nil {
		client = DefaultHTTPClient(15 * time.Second)
	}
	if strings.TrimSpace(baseURL) == "" {
		return CheckResult{}, errors.New("release URL is not configured (pass --url, set LUR_RELEASE_URL, or configure update.release_url in lur.yaml)")
	}
	if platform == "" {
		platform = CurrentPlatform()
	}

	manifestURL := strings.TrimSpace(baseURL)
	if !strings.HasSuffix(manifestURL, ".json") {
		manifestURL = strings.TrimRight(manifestURL, "/") + "/latest.json"
	}
	origURL, err := url.Parse(manifestURL)
	if err != nil {
		return CheckResult{}, fmt.Errorf("parse manifest URL %s: %w", manifestURL, err)
	}

	resolvedManifestURL := manifestURL
	origCheck := client.CheckRedirect
	checkClient := *client
	checkClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if origCheck != nil {
			if err := origCheck(req, via); err != nil {
				return err
			}
		} else if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if req.URL != nil && strings.EqualFold(req.URL.Host, origURL.Host) && req.URL.RawQuery == "" {
			resolvedManifestURL = req.URL.String()
		}
		return nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifestURL, nil)
	if err != nil {
		return CheckResult{}, fmt.Errorf("build request for %s: %w", manifestURL, err)
	}
	resp, err := checkClient.Do(req)
	if err != nil {
		return CheckResult{}, fmt.Errorf("fetch release manifest %s: %w", manifestURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return CheckResult{}, fmt.Errorf("fetch release manifest %s: HTTP %d", manifestURL, resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return CheckResult{}, fmt.Errorf("read release manifest %s: %w", manifestURL, err)
	}

	var manifest ReleaseManifest
	if err := json.Unmarshal(body, &manifest); err != nil {
		return CheckResult{}, fmt.Errorf("parse release manifest %s: %w", manifestURL, err)
	}
	if strings.TrimSpace(manifest.Version) == "" {
		return CheckResult{}, fmt.Errorf("release manifest %s missing version", manifestURL)
	}

	asset, ok := manifest.Assets[platform]
	if !ok {
		return CheckResult{}, fmt.Errorf("no release asset found for platform %q in %s", platform, manifestURL)
	}
	sha := strings.ToLower(strings.TrimSpace(asset.SHA256))
	if len(sha) != 64 || !isHex(sha) {
		return CheckResult{}, fmt.Errorf("invalid sha256 %q for platform %q in %s", asset.SHA256, platform, manifestURL)
	}
	asset.SHA256 = sha

	assetRef := strings.TrimSpace(asset.URL)
	if assetRef == "" {
		assetRef = strings.TrimSpace(asset.Filename)
	}
	if assetRef == "" {
		return CheckResult{}, fmt.Errorf("release asset for %q has empty url/filename", platform)
	}

	dlURL, err := resolveAssetURL(resolvedManifestURL, assetRef)
	if err != nil {
		return CheckResult{}, err
	}

	newer, err := IsNewer(currentVersion, manifest.Version)
	if err != nil {
		return CheckResult{}, err
	}

	return CheckResult{
		CurrentVersion:  currentVersion,
		LatestVersion:   strings.TrimPrefix(strings.TrimSpace(manifest.Version), "v"),
		Platform:        platform,
		Asset:           asset,
		DownloadURL:     dlURL,
		UpdateAvailable: newer,
	}, nil
}

// Apply downloads the release asset, verifies SHA-256, smoke-tests `--version`,
// and atomically replaces targetBinaryPath.
func Apply(ctx context.Context, client *http.Client, runner execx.Runner, res CheckResult, targetBinaryPath string) error {
	if client == nil {
		client = DefaultHTTPClient(2 * time.Minute)
	}
	if strings.TrimSpace(targetBinaryPath) == "" {
		return errors.New("target binary path is empty")
	}

	realTarget := targetBinaryPath
	if resolved, err := filepath.EvalSymlinks(targetBinaryPath); err == nil {
		realTarget = resolved
	}
	targetDir := filepath.Dir(realTarget)
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return fmt.Errorf("ensure target directory %s: %w", targetDir, err)
	}

	tmpFile, err := os.CreateTemp(targetDir, ".lur-update-*")
	if err != nil {
		return fmt.Errorf("create temp file in %s: %w", targetDir, err)
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, res.DownloadURL, nil)
	if err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("build download request %s: %w", res.DownloadURL, err)
	}
	resp, err := client.Do(req)
	if err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("download %s: %w", res.DownloadURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		_ = tmpFile.Close()
		return fmt.Errorf("download %s: HTTP %d", res.DownloadURL, resp.StatusCode)
	}

	hasher := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmpFile, hasher), resp.Body); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("write update binary: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close update binary: %w", err)
	}

	actualSHA := hex.EncodeToString(hasher.Sum(nil))
	if actualSHA != res.Asset.SHA256 {
		return fmt.Errorf("sha256 mismatch for %s: got %s, expected %s", res.DownloadURL, actualSHA, res.Asset.SHA256)
	}

	if err := os.Chmod(tmpPath, 0o755); err != nil {
		return fmt.Errorf("chmod 0755 on downloaded binary: %w", err)
	}

	smokeRes, err := runner.Run(ctx, execx.CmdSpec{
		Name: tmpPath,
		Args: []string{"--version"},
	})
	if err != nil {
		return fmt.Errorf("smoke-test of downloaded binary failed: %w", err)
	}
	if !strings.Contains(strings.ToLower(smokeRes.Stdout), "lur") {
		return fmt.Errorf("unexpected --version output from downloaded binary: %q", strings.TrimSpace(smokeRes.Stdout))
	}

	if err := os.Rename(tmpPath, realTarget); err != nil {
		return fmt.Errorf("replace binary %s: %w", realTarget, err)
	}
	cleanup = false
	return nil
}

func resolveAssetURL(manifestURL, assetRef string) (string, error) {
	base, err := url.Parse(manifestURL)
	if err != nil {
		return "", fmt.Errorf("parse manifest URL %s: %w", manifestURL, err)
	}
	ref, err := url.Parse(assetRef)
	if err != nil {
		return "", fmt.Errorf("parse asset URL %s: %w", assetRef, err)
	}
	return base.ResolveReference(ref).String(), nil
}

func isHex(s string) bool {
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return false
		}
	}
	return true
}
