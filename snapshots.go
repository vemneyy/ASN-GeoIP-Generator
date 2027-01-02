package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const maxSnapshotAge = 14 * 24 * time.Hour

var errUnusableSnapshot = errors.New("no usable source snapshot")

// A snapshot is replaced only after the entire response passes the source parser.
func sourceSnapshot[T any](url string, sleep func(time.Duration), parse func(io.Reader) (T, error)) (T, error) {
	dir := os.Getenv("ASN_SNAPSHOT_DIR")
	if dir == "" {
		dir = ".source-snapshots"
	}
	var zero T
	if err := os.MkdirAll(dir, 0755); err != nil {
		return zero, err
	}
	key := sha256.Sum256([]byte(url))
	path := filepath.Join(dir, fmt.Sprintf("%x.snapshot", key))
	value, freshErr := retrySource(url, sleep, func() (T, error) {
		fmt.Println("  Downloading", url)
		resp, err := httpClient.Get(url)
		if err != nil {
			return zero, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return zero, fmt.Errorf("status %d", resp.StatusCode)
		}
		file, err := os.CreateTemp(dir, ".download-*")
		if err != nil {
			return zero, err
		}
		name := file.Name()
		defer os.Remove(name)
		defer file.Close()
		if _, err := io.Copy(file, resp.Body); err != nil {
			return zero, err
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return zero, err
		}
		parsed, err := parse(file)
		if err != nil {
			return zero, err
		}
		if err := file.Close(); err != nil {
			return zero, err
		}
		now := time.Now()
		if err := os.Chtimes(name, now, now); err != nil {
			return zero, err
		}
		if err := os.Rename(name, path); err != nil {
			return zero, err
		}
		return parsed, nil
	})
	if freshErr == nil {
		reportSource(url, "fresh", time.Now())
		return value, nil
	}
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return zero, errors.Join(freshErr, errUnusableSnapshot, err)
		}
		return zero, errors.Join(freshErr, err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return zero, errors.Join(freshErr, err)
	}
	age := time.Since(info.ModTime())
	if age < 0 || age > maxSnapshotAge {
		return zero, errors.Join(freshErr, errUnusableSnapshot, fmt.Errorf("snapshot outside freshness window: %s", info.ModTime()))
	}
	parsed, err := parse(file)
	if err != nil {
		return zero, errors.Join(freshErr, errUnusableSnapshot, fmt.Errorf("snapshot validation: %w", err))
	}
	reportSource(url, "fallback", info.ModTime())
	return parsed, nil
}

func reportSource(url, status string, timestamp time.Time) {
	line := fmt.Sprintf("Source %s: %s (%s)", status, url, timestamp.UTC().Format(time.RFC3339))
	reportSourceLine(line)
}

func reportSourceLine(line string) {
	fmt.Println(line)
	if path := os.Getenv("GITHUB_STEP_SUMMARY"); path != "" {
		if file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0644); err == nil {
			fmt.Fprintln(file, "- "+line)
			file.Close()
		}
	}
}
