package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestSuperviseRestartsAfterErrorAndCrash(t *testing.T) {
	t.Setenv("TALLY_AGENT_HOME", t.TempDir())
	var runs atomic.Int32
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		supervise(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), func(context.Context) error {
			switch runs.Add(1) {
			case 1:
				return errors.New("link failed")
			case 2:
				panic("boom")
			default:
				cancel() // the third run is the healthy one; stop the test there
				return nil
			}
		})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(40 * time.Second):
		t.Fatal("supervise did not return")
	}
	if runs.Load() != 3 {
		t.Fatalf("runs = %d, want 3 (restarted after an error and after a crash)", runs.Load())
	}
}

func TestDownloadChecksSHA256(t *testing.T) {
	body := []byte("setup bytes")
	sum := sha256.Sum256(body)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(body) }))
	defer srv.Close()
	dir := t.TempDir()
	good := filepath.Join(dir, "good.exe")
	if err := download(context.Background(), srv.URL, good, hex.EncodeToString(sum[:])); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(good); string(b) != string(body) {
		t.Fatal("content")
	}
	bad := filepath.Join(dir, "bad.exe")
	if err := download(context.Background(), srv.URL, bad, "00"+hex.EncodeToString(sum[1:])); err == nil {
		t.Fatal("a download with the wrong SHA-256 was accepted")
	}
	if _, err := os.Stat(bad); !os.IsNotExist(err) {
		t.Fatal("a rejected download was kept")
	}
	if _, err := os.Stat(bad + ".part"); !os.IsNotExist(err) {
		t.Fatal("partial file left behind")
	}
}
