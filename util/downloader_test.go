package util

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/ECNU/open-geoip/g"
	geoip "github.com/pieterclaerhout/go-geoip/v2"
)

func buildValidTarGz(t *testing.T, mmdbContent []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	hdr := &tar.Header{
		Name: "GeoLite2-City_20230621/GeoLite2-City.mmdb",
		Mode: 0644,
		Size: int64(len(mmdbContent)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatalf("tar WriteHeader: %v", err)
	}
	if _, err := tw.Write(mmdbContent); err != nil {
		t.Fatalf("tar Write: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar Close: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("gzip Close: %v", err)
	}
	return buf.Bytes()
}

func pseudoRandomBytes(n int) []byte {
	b := make([]byte, n)
	var x uint64 = 0x9e3779b97f4a7c15
	for i := range b {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		b[i] = byte(x)
	}
	return b
}

func TestAutoDownloadPreservesExistingDBOnDownloadError(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "GeoLite2-City.mmdb")
	checksumPath := dbPath + geoip.DefaultChecksumExt

	origContent := []byte("ORIGINAL-VALID-MMDB-CONTENT")
	origChecksum := "old-checksum-123"
	if err := os.WriteFile(dbPath, origContent, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(checksumPath, []byte(origChecksum), 0644); err != nil {
		t.Fatal(err)
	}

	// Build a tar.gz with incompressible data and truncate near the end so tarReader
	// reads the .mmdb header, opens the output file, and fails partway through io.Copy.
	fullTarGz := buildValidTarGz(t, pseudoRandomBytes(128*1024))
	truncatedTarGz := fullTarGz[:len(fullTarGz)-1024]

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/checksum":
			_, _ = w.Write([]byte("new-checksum-456"))
		case "/download":
			_, _ = w.Write(truncatedTarGz)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	origDownloadURL := maxmindDownloadURL
	origChecksumURL := maxmindChecksumURL
	maxmindDownloadURL = srv.URL + "/download"
	maxmindChecksumURL = srv.URL + "/checksum"
	defer func() {
		maxmindDownloadURL = origDownloadURL
		maxmindChecksumURL = origChecksumURL
	}()

	cfg := g.AutoDownloadConfig{
		MaxmindLicenseKey: "test-key",
		TargetFilePath:    dir + string(os.PathSeparator),
		Timeout:           1,
	}

	if _, err := AutoDownloadMaxmindDatabase(cfg); err == nil {
		t.Fatalf("expected error on truncated download, got nil")
	}

	got, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("reading existing db failed: %v", err)
	}
	if !bytes.Equal(got, origContent) {
		t.Fatalf("existing db was corrupted on failed download: got %d bytes, want %d bytes", len(got), len(origContent))
	}
	gotCS, err := os.ReadFile(checksumPath)
	if err != nil {
		t.Fatalf("reading existing checksum failed: %v", err)
	}
	if string(gotCS) != origChecksum {
		t.Fatalf("existing checksum was modified: got %q, want %q", string(gotCS), origChecksum)
	}
}

func TestAutoDownloadUpdatesDBAtomicallyOnSuccess(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "GeoLite2-City.mmdb")
	checksumPath := dbPath + geoip.DefaultChecksumExt

	newContent := []byte("NEW-VALID-MMDB-DATA-PAYLOAD")
	tarGz := buildValidTarGz(t, newContent)
	downloadHits := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/checksum":
			_, _ = w.Write([]byte("checksum-v2"))
		case "/download":
			downloadHits++
			_, _ = w.Write(tarGz)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	origDownloadURL := maxmindDownloadURL
	origChecksumURL := maxmindChecksumURL
	maxmindDownloadURL = srv.URL + "/download"
	maxmindChecksumURL = srv.URL + "/checksum"
	defer func() {
		maxmindDownloadURL = origDownloadURL
		maxmindChecksumURL = origChecksumURL
	}()

	cfg := g.AutoDownloadConfig{
		MaxmindLicenseKey: "test-key",
		TargetFilePath:    dir + string(os.PathSeparator),
		Timeout:           1,
	}

	gotPath, err := AutoDownloadMaxmindDatabase(cfg)
	if err != nil {
		t.Fatalf("AutoDownloadMaxmindDatabase failed: %v", err)
	}
	if gotPath != dbPath {
		t.Fatalf("got path %q, want %q", gotPath, dbPath)
	}

	got, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("reading db failed: %v", err)
	}
	if !bytes.Equal(got, newContent) {
		t.Fatalf("db content mismatch: got %q, want %q", string(got), string(newContent))
	}

	gotCS, err := os.ReadFile(checksumPath)
	if err != nil {
		t.Fatalf("reading checksum failed: %v", err)
	}
	if string(gotCS) != "checksum-v2" {
		t.Fatalf("checksum mismatch: got %q, want %q", string(gotCS), "checksum-v2")
	}

	// Verify no temp files left behind
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected only mmdb and sha256 files in dir, found %d entries", len(entries))
	}

	// Second call should see matching checksum and skip downloading
	if _, err := AutoDownloadMaxmindDatabase(cfg); err != nil {
		t.Fatalf("second AutoDownloadMaxmindDatabase failed: %v", err)
	}
	if downloadHits != 1 {
		t.Fatalf("expected 1 download hit, got %d", downloadHits)
	}
}
