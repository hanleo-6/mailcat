package store

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// OutboxMeta holds persisted metadata for an outbox item.
type OutboxMeta struct {
	Name      string     `json:"name"`
	Size      int64      `json:"size"`
	CreatedAt time.Time  `json:"created"`
	Once      bool       `json:"once"`
	AckedAt   *time.Time `json:"acked_at"`
}

// OutboxItem pairs an outbox ID with its metadata.
type OutboxItem struct {
	ID string
	OutboxMeta
}

func copyFile(src, dst string) (err error) {
	in, err := os.Open(src) //nolint:gosec // caller-provided source file path
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()

	out, err := os.Create(dst) //nolint:gosec // staging destination inside outbox_dir
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()

	if _, err = io.Copy(out, in); err != nil {
		return err
	}
	return out.Sync()
}

// OutboxAdd stages srcPath and publishes it atomically.
func OutboxAdd(outboxDir, srcPath string, once bool) (*OutboxItem, error) {
	info, err := os.Stat(srcPath)
	if err != nil {
		return nil, err
	}

	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", srcPath)
	}
	if err := os.MkdirAll(outboxDir, 0o750); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	var rnd [4]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return nil, fmt.Errorf("generate random bytes: %w", err)
	}
	id := fmt.Sprintf("%016x%x", uint64(now.UnixNano()), rnd)
	tmpDir := filepath.Join(outboxDir, ".tmp-"+id)
	if err := os.Mkdir(tmpDir, 0o750); err != nil {
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(tmpDir)
		}
	}()
	name := filepath.Base(srcPath)
	dstPath := filepath.Join(tmpDir, name)
	if err := os.Link(srcPath, dstPath); err != nil {
		if !errors.Is(err, syscall.EXDEV) {
			return nil, err
		}
		if err := copyFile(srcPath, dstPath); err != nil {
			return nil, err
		}
	}

	meta := OutboxMeta{
		Name: name, Size: info.Size(), CreatedAt: now,
		Once: once,
	}
	metajson, err := json.MarshalIndent(meta, "", " ")
	if err != nil {
		return nil, err
	}
	metapath := filepath.Join(tmpDir, "meta.json")
	if err := os.WriteFile(metapath, metajson, 0o600); err != nil {
		return nil, err
	}

	finalDir := filepath.Join(outboxDir, id)
	if err := os.Rename(tmpDir, finalDir); err != nil {
		return nil, err
	}
	committed = true
	return &OutboxItem{ID: id, OutboxMeta: meta}, nil
}

// ValidOutboxID returns whether id is 24 lowercase hex characters.
func ValidOutboxID(id string) bool {
	if len(id) != 24 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// OutboxList returns the outbox items (non-expired + oldest-first).
func OutboxList(outboxDir string, includeAll bool, ttl time.Duration) ([]OutboxItem, error) {
	entries, err := os.ReadDir(outboxDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	now := time.Now()
	var items []OutboxItem
	for _, entry := range entries {
		if !entry.IsDir() || !ValidOutboxID(entry.Name()) {
			continue
		}
		//nolint:gosec // entry.Name() is validated by ValidOutboxID
		contents, err := os.ReadFile(filepath.Join(outboxDir, entry.Name(), "meta.json"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		var meta OutboxMeta
		if err := json.Unmarshal(contents, &meta); err != nil {
			return nil, err
		}
		if ttl > 0 && now.Sub(meta.CreatedAt) > ttl {
			continue
		}
		if !includeAll && meta.AckedAt != nil {
			continue
		}
		items = append(items, OutboxItem{ID: entry.Name(), OutboxMeta: meta})
	}
	return items, nil
}

// OutboxRemove deletes a single outbox item by ID.
func OutboxRemove(outboxDir string, id string) error {
	if !ValidOutboxID(id) {
		return fmt.Errorf("invalid outbox id %q", id)
	}
	target := filepath.Join(outboxDir, id)
	if _, err := os.Stat(target); err != nil {
		return err
	}
	return os.RemoveAll(target)
}

// OutboxRemoveAll deletes all published outbox items.
func OutboxRemoveAll(outboxDir string) (int, error) {
	entries, err := os.ReadDir(outboxDir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	removed := 0
	for _, entry := range entries {
		if !entry.IsDir() || !ValidOutboxID(entry.Name()) {
			continue
		}
		err := os.RemoveAll(filepath.Join(outboxDir, entry.Name()))
		if err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}

func readOutboxMeta(itemDir string) (OutboxMeta, error) {
	var meta OutboxMeta
	//nolint:gosec // itemDir is constructed from a validated outbox ID
	contents, err := os.ReadFile(filepath.Join(itemDir, "meta.json"))
	if err != nil {
		return meta, err
	}
	if err := json.Unmarshal(contents, &meta); err != nil {
		return meta, err
	}
	return meta, nil
}

func writeMetaAtomic(itemDir string, meta OutboxMeta) error {
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(itemDir, ".meta-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, filepath.Join(itemDir, "meta.json")); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// OutboxOpen opens a valid, non-expired outbox item's file.
func OutboxOpen(outboxDir, id string, ttl time.Duration) (*os.File, *OutboxMeta, error) {
	if !ValidOutboxID(id) {
		return nil, nil, os.ErrNotExist
	}
	itemDir := filepath.Join(outboxDir, id)
	meta, err := readOutboxMeta(itemDir)
	if err != nil {
		return nil, nil, err
	}
	if ttl > 0 && time.Since(meta.CreatedAt) > ttl {
		return nil, nil, os.ErrNotExist
	}
	//nolint:gosec // id is validated by ValidOutboxID and meta.Name is passed through filepath.Base
	f, err := os.Open(filepath.Join(itemDir, filepath.Base(meta.Name)))
	if err != nil {
		return nil, nil, err
	}
	return f, &meta, nil
}

// OutboxAck sets item for given ID as acked, or deletes it if once/deleteOnPull is set.
func OutboxAck(outboxDir, id string, deleteOnPull bool, ttl time.Duration) (string, error) {
	if !ValidOutboxID(id) {
		return "", os.ErrNotExist
	}
	itemDir := filepath.Join(outboxDir, id)
	meta, err := readOutboxMeta(itemDir)
	if err != nil {
		return "", err
	}
	if ttl > 0 && time.Since(meta.CreatedAt) > ttl {
		return "", os.ErrNotExist
	}
	if meta.Once || deleteOnPull {
		if err := os.RemoveAll(itemDir); err != nil {
			return "", err
		}
		return "deleted", nil
	}
	if meta.AckedAt != nil {
		return "acked", nil
	}
	now := time.Now().UTC()
	meta.AckedAt = &now
	if err := writeMetaAtomic(itemDir, meta); err != nil {
		return "", err
	}
	return "acked", nil
}

// OutboxPrune removes published outbox items older than ttl.
func OutboxPrune(outboxDir string, ttl time.Duration) (int, error) {
	if ttl <= 0 {
		return 0, nil
	}
	entries, err := os.ReadDir(outboxDir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	now := time.Now()
	removed := 0
	for _, entry := range entries {
		if !entry.IsDir() || !ValidOutboxID(entry.Name()) {
			continue
		}
		itemDir := filepath.Join(outboxDir, entry.Name())
		meta, err := readOutboxMeta(itemDir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return removed, err
		}
		if now.Sub(meta.CreatedAt) > ttl {
			if err := os.RemoveAll(itemDir); err != nil {
				return removed, err
			}
			removed++
		}
	}
	return removed, nil
}
