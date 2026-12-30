package util

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ECNU/open-geoip/g"
	geoip "github.com/pieterclaerhout/go-geoip/v2"
	"github.com/toolkits/pkg/logger"
)

const (
	DefaultDownloadTimeout = 3
	DefaultTargetFilePath  = "./"
)

var (
	maxmindDownloadURL = geoip.DefaultDownloadURL
	maxmindChecksumURL = geoip.DefaultChecksumURL
)

func AutoDownloadMaxmindDatabase(config g.AutoDownloadConfig) (string, error) {
	if config.MaxmindLicenseKey == "" {
		config.MaxmindLicenseKey = os.Getenv("MAXMIND_LICENSE_KEY")
	}

	if config.Timeout == 0 {
		config.Timeout = DefaultDownloadTimeout
	}

	if config.TargetFilePath == "" {
		config.TargetFilePath = DefaultTargetFilePath
	}

	dbPath := filepath.Join(config.TargetFilePath, "GeoLite2-City.mmdb")
	timeout := time.Duration(config.Timeout) * time.Minute

	downloader := geoip.NewDatabaseDownloader(config.MaxmindLicenseKey, dbPath, timeout)
	downloader.DownloadURL = maxmindDownloadURL
	downloader.ChecksumURL = maxmindChecksumURL

	logger.Debug("Checking if the database needs updating")

	localChecksum, err := downloader.LocalChecksum()
	if err != nil {
		return dbPath, err
	}

	remoteChecksum, err := downloader.RemoteChecksum()
	if err != nil {
		return dbPath, err
	}

	logger.Debug("Local checksum: ", localChecksum)
	logger.Debug("Remote checksum:", remoteChecksum)

	if localChecksum == remoteChecksum && remoteChecksum != "" {
		logger.Debug("Database is up-to-date, no download needed")
		return dbPath, nil
	}

	logger.Info("Database not found or outdated, downloading")

	targetDir := filepath.Dir(dbPath)
	if err := os.MkdirAll(targetDir, 0755); err != nil {
		return dbPath, err
	}

	tmpFile, err := os.CreateTemp(targetDir, "GeoLite2-City-*.mmdb.tmp")
	if err != nil {
		return dbPath, err
	}
	tmpPath := tmpFile.Name()
	tmpChecksumPath := tmpPath + geoip.DefaultChecksumExt
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return dbPath, err
	}
	defer func() {
		_ = os.Remove(tmpPath)
		_ = os.Remove(tmpChecksumPath)
	}()

	tmpDownloader := geoip.NewDatabaseDownloader(config.MaxmindLicenseKey, tmpPath, timeout)
	tmpDownloader.DownloadURL = maxmindDownloadURL
	tmpDownloader.ChecksumURL = maxmindChecksumURL

	if err := tmpDownloader.Download(); err != nil {
		return dbPath, err
	}

	info, err := os.Stat(tmpPath)
	if err != nil {
		return dbPath, err
	}
	if info.Size() == 0 {
		return dbPath, fmt.Errorf("downloaded database file is empty")
	}

	downloadedChecksum, err := tmpDownloader.LocalChecksum()
	if err != nil {
		return dbPath, err
	}
	if downloadedChecksum != remoteChecksum {
		return dbPath, fmt.Errorf("checksum mismatch after download: got %q, expected %q", downloadedChecksum, remoteChecksum)
	}

	if err := os.Rename(tmpPath, dbPath); err != nil {
		return dbPath, err
	}
	if err := os.Rename(tmpChecksumPath, dbPath+geoip.DefaultChecksumExt); err != nil {
		return dbPath, err
	}

	logger.Info("Database downloaded succesfully")
	return dbPath, nil
}
