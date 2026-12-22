package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lnxgrm/lur/internal/execx"
)

func TestSemVerComparison(t *testing.T) {
	cases := []struct {
		cur  string
		lat  string
		want bool
	}{
		{"0.1.0", "0.2.0", true},
		{"v0.2.0", "0.10.0", true},
		{"0.2.0", "0.2.0", false},
		{"0.3.0", "0.2.0", false},
		{"dev", "0.1.0", true},
		{"0.2.0-rc1", "0.2.0", true},
	}
	for _, tc := range cases {
		got, err := IsNewer(tc.cur, tc.lat)
		if err != nil {
			t.Fatalf("IsNewer(%q, %q) error: %v", tc.cur, tc.lat, err)
		}
		if got != tc.want {
			t.Errorf("IsNewer(%q, %q) = %v, want %v", tc.cur, tc.lat, got, tc.want)
		}
	}
}

func TestCheckAndApplySuccessAndTamperRejection(t *testing.T) {
	validPayload := []byte("#!/bin/sh\necho 'lur version 0.2.0'\n")
	sum := sha256.Sum256(validPayload)
	validSHA := hex.EncodeToString(sum[:])

	badScriptPayload := []byte("#!/bin/sh\nexit 1\n")
	badSum := sha256.Sum256(badScriptPayload)
	badScriptSHA := hex.EncodeToString(badSum[:])

	serveManifest := ReleaseManifest{
		Version: "0.2.0",
		Assets: map[string]ReleaseAsset{
			"linux/amd64": {
				Filename: "lur-linux-amd64",
				URL:      "lur-linux-amd64",
				SHA256:   validSHA,
			},
		},
	}

	var servePayload = validPayload
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(serveManifest)
		case "/lur-linux-amd64":
			_, _ = w.Write(servePayload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	res, err := Check(ctx, srv.Client(), srv.URL, "0.1.0", "linux/amd64")
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if !res.UpdateAvailable || res.LatestVersion != "0.2.0" {
		t.Fatalf("unexpected CheckResult: %+v", res)
	}

	binDir := t.TempDir()
	targetBin := filepath.Join(binDir, "lur")
	if err := os.WriteFile(targetBin, []byte("#!/bin/sh\necho 'lur version 0.1.0'\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Successful atomic update with real runner executing the shell mock binary
	if err := Apply(ctx, srv.Client(), execx.NewOSRunner(), res, targetBin); err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	gotBytes, err := os.ReadFile(targetBin)
	if err != nil || string(gotBytes) != string(validPayload) {
		t.Fatalf("updated binary content mismatch: got=%q err=%v", string(gotBytes), err)
	}
	info, err := os.Stat(targetBin)
	if err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("expected mode 0755, got %v err=%v", info.Mode().Perm(), err)
	}

	// 2. Up-to-date check returns UpdateAvailable == false
	upToDate, err := Check(ctx, srv.Client(), srv.URL, "0.2.0", "linux/amd64")
	if err != nil || upToDate.UpdateAvailable {
		t.Fatalf("expected UpdateAvailable=false for 0.2.0, got %+v err=%v", upToDate, err)
	}

	// 3. Tampered payload (SHA-256 mismatch) must abort and leave targetBin intact
	servePayload = []byte("TAMPERED")
	if err := Apply(ctx, srv.Client(), execx.NewOSRunner(), res, targetBin); err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Fatalf("expected sha256 mismatch error, got %v", err)
	}
	stillValid, _ := os.ReadFile(targetBin)
	if string(stillValid) != string(validPayload) {
		t.Fatal("target binary was modified despite sha256 mismatch")
	}

	// 4. Failing smoke-test binary must abort and leave targetBin intact
	servePayload = badScriptPayload
	res.Asset.SHA256 = badScriptSHA
	if err := Apply(ctx, srv.Client(), execx.NewOSRunner(), res, targetBin); err == nil || !strings.Contains(err.Error(), "smoke-test") {
		t.Fatalf("expected smoke-test failure, got %v", err)
	}
	stillValid, _ = os.ReadFile(targetBin)
	if string(stillValid) != string(validPayload) {
		t.Fatal("target binary was modified despite smoke-test failure")
	}

	// Ensure no leftover temp files remain
	entries, _ := os.ReadDir(binDir)
	if len(entries) != 1 {
		t.Fatalf("expected only 1 file in binDir, got %d", len(entries))
	}
}

func TestCheckResolvesRelativeURLAfterRedirect(t *testing.T) {
	sha := strings.Repeat("a", 64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest/download/latest.json":
			http.Redirect(w, r, "/releases/download/v0.2.0/latest.json", http.StatusFound)
		case "/releases/download/v0.2.0/latest.json":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(ReleaseManifest{
				Version: "0.2.0",
				Assets: map[string]ReleaseAsset{
					"linux/amd64": {
						Filename: "lur-linux-amd64",
						URL:      "lur-linux-amd64",
						SHA256:   sha,
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	res, err := Check(context.Background(), srv.Client(), srv.URL+"/releases/latest/download", "0.1.0", "linux/amd64")
	if err != nil {
		t.Fatalf("Check with redirect failed: %v", err)
	}
	want := srv.URL + "/releases/download/v0.2.0/lur-linux-amd64"
	if res.DownloadURL != want {
		t.Errorf("DownloadURL = %q, want %q", res.DownloadURL, want)
	}
}

func TestCheckIgnoresCrossOriginCDNRedirect(t *testing.T) {
	payload := []byte("#!/bin/sh\necho 'lur version 0.2.0'\n")
	sum := sha256.Sum256(payload)
	sha := hex.EncodeToString(sum[:])

	cdnSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/github-production-release-asset/1234/uuid-manifest":
			if r.URL.Query().Get("sig") != "abc" {
				http.Error(w, "bad sig", http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(ReleaseManifest{
				Version: "0.2.0",
				Assets: map[string]ReleaseAsset{
					"linux/amd64": {
						Filename: "lur-linux-amd64",
						URL:      "lur-linux-amd64",
						SHA256:   sha,
					},
				},
			})
		case "/github-production-release-asset/1234/uuid-bin":
			if r.URL.Query().Get("sig") != "def" {
				http.Error(w, "bad sig", http.StatusForbidden)
				return
			}
			_, _ = w.Write(payload)
		default:
			http.Error(w, "cdn error", 618)
		}
	}))
	defer cdnSrv.Close()

	var originSrv *httptest.Server
	originSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest/download/latest.json":
			http.Redirect(w, r, originSrv.URL+"/releases/download/v0.2.0/latest.json", http.StatusFound)
		case "/releases/download/v0.2.0/latest.json":
			http.Redirect(w, r, cdnSrv.URL+"/github-production-release-asset/1234/uuid-manifest?sig=abc", http.StatusFound)
		case "/releases/download/v0.2.0/lur-linux-amd64":
			http.Redirect(w, r, cdnSrv.URL+"/github-production-release-asset/1234/uuid-bin?sig=def", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer originSrv.Close()

	ctx := context.Background()
	res, err := Check(ctx, originSrv.Client(), originSrv.URL+"/releases/latest/download", "0.1.0", "linux/amd64")
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	want := originSrv.URL + "/releases/download/v0.2.0/lur-linux-amd64"
	if res.DownloadURL != want {
		t.Fatalf("DownloadURL = %q, want %q", res.DownloadURL, want)
	}

	targetBin := filepath.Join(t.TempDir(), "lur")
	if err := os.WriteFile(targetBin, []byte("#!/bin/sh\necho 'lur version 0.1.0'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Apply(ctx, originSrv.Client(), execx.NewOSRunner(), res, targetBin); err != nil {
		t.Fatalf("Apply across CDN redirect failed: %v", err)
	}
}
