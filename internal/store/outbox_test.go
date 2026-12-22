package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestValidOutboxID(t *testing.T) {
	cases := []struct {
		name string
		id   string
		want bool
	}{
		{"valid 24 hex", "0123456789abcdef01234567", true},
		{"too short", "0123456789abcdef0123456", false},
		{"too long", "0123456789abcdef012345678", false},
		{"uppercase hex rejected", "0123456789ABCDEF01234567", false},
		{"non-hex char", "0123456789abcdef0123456g", false},
		{"path traversal", "../../etc/passwd01234567", false},
		{"dot tmp prefix", ".tmp-0123456789abcdef012", false},
		{"empty", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ValidOutboxID(tc.id); got != tc.want {
				t.Errorf("ValidOutboxID(%q) = %v, want %v", tc.id, got, tc.want)
			}
		})
	}
}

func TestOutboxAddOrderAndList(t *testing.T) {
	outbox := t.TempDir()
	srcDir := t.TempDir()

	var created []*OutboxItem
	for _, name := range []string{"first.txt", "second.txt", "third.txt"} {
		src := filepath.Join(srcDir, name)
		if err := os.WriteFile(src, []byte("content of "+name), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		item, err := OutboxAdd(outbox, src, name == "second.txt")
		if err != nil {
			t.Fatalf("OutboxAdd(%s): %v", name, err)
		}
		if !ValidOutboxID(item.ID) {
			t.Fatalf("generated invalid ID: %q", item.ID)
		}
		created = append(created, item)
		time.Sleep(2 * time.Millisecond)
	}

	// IDs created in sequence must sort in creation order.
	if !(created[0].ID < created[1].ID && created[1].ID < created[2].ID) {
		t.Fatalf("IDs not strictly ordered: %s, %s, %s", created[0].ID, created[1].ID, created[2].ID)
	}

	// Create a .tmp-* staging directory; OutboxList must ignore it.
	tmpStage := filepath.Join(outbox, ".tmp-0123456789abcdef01234567")
	if err := os.Mkdir(tmpStage, 0o755); err != nil {
		t.Fatalf("mkdir tmpStage: %v", err)
	}

	items, err := OutboxList(outbox, false, time.Hour)
	if err != nil {
		t.Fatalf("OutboxList: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("listed %d items, want 3", len(items))
	}
	if items[0].Name != "first.txt" || items[1].Name != "second.txt" || items[2].Name != "third.txt" {
		t.Errorf("items out of order: %+v", items)
	}
	if !items[1].Once || items[0].Once {
		t.Errorf("once flag mismatch: items[0].Once=%v items[1].Once=%v", items[0].Once, items[1].Once)
	}
}

func TestOutboxListFiltersAckedAndExpired(t *testing.T) {
	outbox := t.TempDir()
	src := filepath.Join(t.TempDir(), "doc.pdf")
	if err := os.WriteFile(src, []byte("pdf"), 0o644); err != nil {
		t.Fatalf("write src: %v", err)
	}

	itemPending, err := OutboxAdd(outbox, src, false)
	if err != nil {
		t.Fatalf("OutboxAdd pending: %v", err)
	}
	time.Sleep(2 * time.Millisecond)
	itemAcked, err := OutboxAdd(outbox, src, false)
	if err != nil {
		t.Fatalf("OutboxAdd acked: %v", err)
	}
	time.Sleep(2 * time.Millisecond)
	itemExpired, err := OutboxAdd(outbox, src, false)
	if err != nil {
		t.Fatalf("OutboxAdd expired: %v", err)
	}

	// Mark itemAcked as acknowledged.
	now := time.Now().UTC()
	ackedMeta := itemAcked.OutboxMeta
	ackedMeta.AckedAt = &now
	writeTestMeta(t, filepath.Join(outbox, itemAcked.ID, "meta.json"), ackedMeta)

	// Backdate itemExpired beyond TTL.
	expMeta := itemExpired.OutboxMeta
	expMeta.CreatedAt = time.Now().UTC().Add(-2 * time.Hour)
	writeTestMeta(t, filepath.Join(outbox, itemExpired.ID, "meta.json"), expMeta)

	// Default listing: only pending item.
	pending, err := OutboxList(outbox, false, time.Hour)
	if err != nil {
		t.Fatalf("OutboxList(includeAll=false): %v", err)
	}
	if len(pending) != 1 || pending[0].ID != itemPending.ID {
		t.Fatalf("pending = %+v, want only %s", pending, itemPending.ID)
	}

	// includeAll=true: pending + acked, still excluding expired.
	all, err := OutboxList(outbox, true, time.Hour)
	if err != nil {
		t.Fatalf("OutboxList(includeAll=true): %v", err)
	}
	if len(all) != 2 || all[0].ID != itemPending.ID || all[1].ID != itemAcked.ID {
		t.Fatalf("all = %+v, want [%s, %s]", all, itemPending.ID, itemAcked.ID)
	}
}

func TestOutboxAddRejectsDirectory(t *testing.T) {
	outbox := t.TempDir()
	dir := t.TempDir()
	if _, err := OutboxAdd(outbox, dir, false); err == nil {
		t.Fatalf("OutboxAdd on directory succeeded, want error")
	}
}

func TestCopyFileFallback(t *testing.T) {
	src := filepath.Join(t.TempDir(), "big.bin")
	dst := filepath.Join(t.TempDir(), "big-copy.bin")
	payload := bytes.Repeat([]byte("mailcat!"), 8192)
	if err := os.WriteFile(src, payload, 0o644); err != nil {
		t.Fatalf("write src: %v", err)
	}
	if err := copyFile(src, dst); err != nil {
		t.Fatalf("copyFile: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read dst: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("copied content mismatch")
	}
}

func TestOutboxRemoveAndRemoveAll(t *testing.T) {
	outbox := t.TempDir()
	src := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(src, []byte("hello"), 0o644); err != nil {
		t.Fatalf("write src: %v", err)
	}

	item1, err := OutboxAdd(outbox, src, false)
	if err != nil {
		t.Fatalf("OutboxAdd 1: %v", err)
	}
	item2, err := OutboxAdd(outbox, src, false)
	if err != nil {
		t.Fatalf("OutboxAdd 2: %v", err)
	}

	// Invalid ID must fail.
	if err := OutboxRemove(outbox, "../escape"); err == nil {
		t.Errorf("OutboxRemove with traversal ID succeeded, want error")
	}

	// Removing item1 succeeds; removing again returns ErrNotExist.
	if err := OutboxRemove(outbox, item1.ID); err != nil {
		t.Fatalf("OutboxRemove(%s): %v", item1.ID, err)
	}
	if err := OutboxRemove(outbox, item1.ID); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("second OutboxRemove(%s) err = %v, want os.ErrNotExist", item1.ID, err)
	}

	// Leave a .tmp-* dir to confirm OutboxRemoveAll does not touch in-flight staging dirs.
	tmpStage := filepath.Join(outbox, ".tmp-0123456789abcdef01234567")
	if err := os.Mkdir(tmpStage, 0o755); err != nil {
		t.Fatalf("mkdir tmpStage: %v", err)
	}

	removed, err := OutboxRemoveAll(outbox)
	if err != nil {
		t.Fatalf("OutboxRemoveAll: %v", err)
	}
	if removed != 1 {
		t.Errorf("removed = %d, want 1 (only %s)", removed, item2.ID)
	}
	if _, err := os.Stat(tmpStage); err != nil {
		t.Errorf("OutboxRemoveAll deleted .tmp-* staging dir: %v", err)
	}
}

func TestOutboxListNeverSeesPartialDuringConcurrentAdd(t *testing.T) {
	outbox := t.TempDir()
	src := filepath.Join(t.TempDir(), "data.bin")
	payload := bytes.Repeat([]byte("X"), 512*1024)
	if err := os.WriteFile(src, payload, 0o644); err != nil {
		t.Fatalf("write src: %v", err)
	}

	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			default:
				items, err := OutboxList(outbox, true, time.Hour)
				if err != nil {
					t.Errorf("concurrent OutboxList error: %v", err)
					return
				}
				for _, it := range items {
					if !ValidOutboxID(it.ID) {
						t.Errorf("saw invalid ID during concurrent add: %q", it.ID)
					}
					dataPath := filepath.Join(outbox, it.ID, it.Name)
					info, err := os.Stat(dataPath)
					if err != nil || info.Size() != int64(len(payload)) {
						t.Errorf("saw incomplete item %s: err=%v info=%v", it.ID, err, info)
					}
				}
			}
		}
	}()

	for i := 0; i < 10; i++ {
		if _, err := OutboxAdd(outbox, src, false); err != nil {
			t.Fatalf("OutboxAdd %d: %v", i, err)
		}
	}
	close(done)
	wg.Wait()
}

func writeTestMeta(t *testing.T, path string, meta OutboxMeta) {
	t.Helper()
	b, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		t.Fatalf("marshal meta: %v", err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatalf("write meta: %v", err)
	}
}

func TestOutboxOpenAckAndPrune(t *testing.T) {
	outbox := t.TempDir()
	src := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(src, []byte("hello outbox"), 0o644); err != nil {
		t.Fatalf("write src: %v", err)
	}

	itemNormal, err := OutboxAdd(outbox, src, false)
	if err != nil {
		t.Fatalf("OutboxAdd normal: %v", err)
	}
	itemOnce, err := OutboxAdd(outbox, src, true)
	if err != nil {
		t.Fatalf("OutboxAdd once: %v", err)
	}
	itemExpired, err := OutboxAdd(outbox, src, false)
	if err != nil {
		t.Fatalf("OutboxAdd expired: %v", err)
	}
	expMeta := itemExpired.OutboxMeta
	expMeta.CreatedAt = time.Now().UTC().Add(-2 * time.Hour)
	writeTestMeta(t, filepath.Join(outbox, itemExpired.ID, "meta.json"), expMeta)

	// Open valid item.
	f, meta, err := OutboxOpen(outbox, itemNormal.ID, time.Hour)
	if err != nil {
		t.Fatalf("OutboxOpen: %v", err)
	}
	f.Close()
	if meta.Name != "notes.txt" {
		t.Errorf("meta.Name = %q, want notes.txt", meta.Name)
	}

	// Open invalid or expired item returns ErrNotExist.
	if _, _, err := OutboxOpen(outbox, "../evil", time.Hour); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("OutboxOpen traversal err = %v, want ErrNotExist", err)
	}
	if _, _, err := OutboxOpen(outbox, itemExpired.ID, time.Hour); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("OutboxOpen expired err = %v, want ErrNotExist", err)
	}

	// Ack normal item twice -> idempotent "acked", preserves original acked_at.
	st1, err := OutboxAck(outbox, itemNormal.ID, false, time.Hour)
	if err != nil || st1 != "acked" {
		t.Fatalf("first ack = %q, %v; want acked", st1, err)
	}
	m1, _ := readOutboxMeta(filepath.Join(outbox, itemNormal.ID))
	if m1.AckedAt == nil {
		t.Fatalf("expected AckedAt to be set")
	}
	time.Sleep(5 * time.Millisecond)
	st2, err := OutboxAck(outbox, itemNormal.ID, false, time.Hour)
	if err != nil || st2 != "acked" {
		t.Fatalf("second ack = %q, %v; want acked", st2, err)
	}
	m2, _ := readOutboxMeta(filepath.Join(outbox, itemNormal.ID))
	if !m2.AckedAt.Equal(*m1.AckedAt) {
		t.Errorf("second ack changed AckedAt from %v to %v", m1.AckedAt, m2.AckedAt)
	}

	// Ack --once item deletes directory.
	stOnce, err := OutboxAck(outbox, itemOnce.ID, false, time.Hour)
	if err != nil || stOnce != "deleted" {
		t.Fatalf("once ack = %q, %v; want deleted", stOnce, err)
	}
	if _, err := os.Stat(filepath.Join(outbox, itemOnce.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("once item directory still exists after ack")
	}

	// Prune removes only itemExpired, leaving itemNormal and any .tmp-* intact.
	tmpStage := filepath.Join(outbox, ".tmp-0123456789abcdef01234567")
	_ = os.Mkdir(tmpStage, 0o755)
	pruned, err := OutboxPrune(outbox, time.Hour)
	if err != nil {
		t.Fatalf("OutboxPrune: %v", err)
	}
	if pruned != 1 {
		t.Errorf("pruned = %d, want 1", pruned)
	}
	if _, err := os.Stat(filepath.Join(outbox, itemExpired.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expired item should have been pruned")
	}
	if _, err := os.Stat(filepath.Join(outbox, itemNormal.ID)); err != nil {
		t.Errorf("non-expired item should still exist: %v", err)
	}
	if _, err := os.Stat(tmpStage); err != nil {
		t.Errorf(".tmp-* dir should not be pruned: %v", err)
	}
}
