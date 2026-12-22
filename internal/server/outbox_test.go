package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hanleo-6/mailcat/internal/config"
	"github.com/hanleo-6/mailcat/internal/store"
)

func TestOutboxListAndAckWorkflow(t *testing.T) {
	srv, cfg := newTestServer(t, 0)

	// Empty outbox returns [] (not null).
	req := httptest.NewRequest(http.MethodGet, "/outbox", nil)
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("empty GET /outbox = %d %q, want 200 []", rec.Code, rec.Body.String())
	}

	// Add one normal item and one --once item.
	srcDir := t.TempDir()
	f1 := filepath.Join(srcDir, "notes.pdf")
	f2 := filepath.Join(srcDir, "secret.txt")
	_ = os.WriteFile(f1, []byte("pdf-bytes"), 0o644)
	_ = os.WriteFile(f2, []byte("secret-bytes"), 0o644)

	normal, err := store.OutboxAdd(cfg.OutboxDir, f1, false)
	if err != nil {
		t.Fatalf("OutboxAdd normal: %v", err)
	}
	time.Sleep(2 * time.Millisecond)
	onceItem, err := store.OutboxAdd(cfg.OutboxDir, f2, true)
	if err != nil {
		t.Fatalf("OutboxAdd once: %v", err)
	}

	// Ack normal item twice -> 200 {"status":"acked"} both times.
	for i := 1; i <= 2; i++ {
		req = httptest.NewRequest(http.MethodPost, "/outbox/"+normal.ID+"/ack", nil)
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
		rec = httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("ack #%d status = %d, want 200", i, rec.Code)
		}
		var body map[string]string
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if body["status"] != "acked" {
			t.Errorf("ack #%d status field = %q, want acked", i, body["status"])
		}
	}

	// Default GET /outbox hides acked normal item, still shows onceItem.
	req = httptest.NewRequest(http.MethodGet, "/outbox", nil)
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	var listed []outboxResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &listed)
	if len(listed) != 1 || listed[0].ID != onceItem.ID {
		t.Fatalf("default GET /outbox = %+v, want only %s", listed, onceItem.ID)
	}

	// GET /outbox?all=1 includes the acked item with acked=true.
	req = httptest.NewRequest(http.MethodGet, "/outbox?all=1", nil)
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	var listedAll []outboxResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &listedAll)
	if len(listedAll) != 2 || !listedAll[0].Acked || listedAll[1].Acked {
		t.Fatalf("GET /outbox?all=1 = %+v, want [acked=true, acked=false]", listedAll)
	}

	// Ack --once item -> 200 {"status":"deleted"} and gone from disk.
	req = httptest.NewRequest(http.MethodPost, "/outbox/"+onceItem.ID+"/ack", nil)
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("once ack status = %d, want 200", rec.Code)
	}
	var delBody map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &delBody)
	if delBody["status"] != "deleted" {
		t.Errorf("once ack status field = %q, want deleted", delBody["status"])
	}
	if _, err := os.Stat(filepath.Join(cfg.OutboxDir, onceItem.ID)); !os.IsNotExist(err) {
		t.Errorf("--once item still exists on disk after ack")
	}
}

func TestOutboxDownloadRangeAndTraversal404(t *testing.T) {
	srv, cfg := newTestServer(t, 0)

	payload := bytes.Repeat([]byte("0123456789"), 50) // 500 bytes
	src := filepath.Join(t.TempDir(), "my file.bin")
	_ = os.WriteFile(src, payload, 0o644)

	item, err := store.OutboxAdd(cfg.OutboxDir, src, false)
	if err != nil {
		t.Fatalf("OutboxAdd: %v", err)
	}

	// Range request: bytes=0-99 -> 206 with 100 bytes and Content-Disposition.
	req := httptest.NewRequest(http.MethodGet, "/outbox/"+item.ID, nil)
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	req.Header.Set("Range", "bytes=0-99")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusPartialContent {
		t.Fatalf("Range GET status = %d, want 206", rec.Code)
	}
	if rec.Body.Len() != 100 || !bytes.Equal(rec.Body.Bytes(), payload[:100]) {
		t.Fatalf("Range GET body len = %d, want 100 matching payload[:100]", rec.Body.Len())
	}
	wantCD := "attachment; filename*=UTF-8''my%20file.bin"
	if got := rec.Header().Get("Content-Disposition"); got != wantCD {
		t.Errorf("Content-Disposition = %q, want %q", got, wantCD)
	}

	// Path traversal and malformed IDs -> 404.
	badPaths := []string{
		"/outbox/..%2F..%2Fetc%2Fpasswd",
		"/outbox/not-a-valid-id",
		"/outbox/0123456789ABCDEF01234567", // uppercase
		"/outbox/000000000000000000000000", // valid format, nonexistent
	}
	for _, p := range badPaths {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s status = %d, want 404", p, rec.Code)
		}
	}
}

func TestServerPrunerRemovesExpiredItems(t *testing.T) {
	cfg, err := config.Default()
	if err != nil {
		t.Fatalf("Default(): %v", err)
	}
	cfg.Listen = []string{"127.0.0.1:0"}
	cfg.Token = "tok"
	cfg.InboxDir = t.TempDir()
	cfg.OutboxDir = t.TempDir()
	cfg.OutboxTTL = config.Duration{Duration: 40 * time.Millisecond}
	cfg.PruneInterval = config.Duration{Duration: 25 * time.Millisecond}

	src := filepath.Join(t.TempDir(), "ephemeral.txt")
	_ = os.WriteFile(src, []byte("bye"), 0o644)
	item, err := store.OutboxAdd(cfg.OutboxDir, src, false)
	if err != nil {
		t.Fatalf("OutboxAdd: %v", err)
	}

	srv := New(cfg, log.New(io.Discard, "", 0))
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Run(ctx) }()

	deadline := time.Now().Add(2 * time.Second)
	removed := false
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(cfg.OutboxDir, item.ID)); os.IsNotExist(err) {
			removed = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	cancel()
	if runErr := <-errCh; runErr != nil {
		t.Fatalf("Server.Run error: %v", runErr)
	}
	if !removed {
		t.Fatalf("expired outbox item %s was not pruned within timeout", item.ID)
	}
}
