package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestVerifiedSnapshotFallback(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ASN_SNAPSHOT_DIR", dir)
	body, status := "valid", http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	defer server.Close()
	parse := func(r io.Reader) (string, error) {
		b, err := io.ReadAll(r)
		if err != nil {
			return "", err
		}
		if string(b) != "valid" {
			return "", fmt.Errorf("invalid content")
		}
		return string(b), nil
	}
	read := func() (string, error) { return sourceSnapshot(server.URL, func(time.Duration) {}, parse) }
	if got, err := read(); err != nil || got != "valid" {
		t.Fatalf("fresh %q: %v", got, err)
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.snapshot"))
	if err != nil || len(files) != 1 {
		t.Fatalf("snapshots %v: %v", files, err)
	}
	info, err := os.Stat(files[0])
	if err != nil {
		t.Fatal(err)
	}
	body = "corrupt"
	if got, err := read(); err != nil || got != "valid" {
		t.Fatalf("fallback %q: %v", got, err)
	}
	after, err := os.Stat(files[0])
	if err != nil || !after.ModTime().Equal(info.ModTime()) {
		t.Fatalf("fallback changed snapshot age: %v", err)
	}
	status = http.StatusServiceUnavailable
	old := time.Now().Add(-maxSnapshotAge - time.Hour)
	if err := os.Chtimes(files[0], old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := read(); err == nil {
		t.Fatal("expired snapshot accepted")
	}
	if err := os.WriteFile(files[0], []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := read(); err == nil {
		t.Fatal("corrupt snapshot accepted")
	}
}
