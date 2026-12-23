package server

import (
	"errors"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/hanleo-6/mailcat/internal/store"
)

type outboxResponse struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"created"`
	Once      bool      `json:"once"`
	Acked     bool      `json:"acked"`
}

func (s *Server) handleOutboxGet(w http.ResponseWriter, r *http.Request) {
	includeAll := r.URL.Query().Get("all") == "1"
	items, err := store.OutboxList(s.cfg.OutboxDir, includeAll, s.cfg.OutboxTTL.Duration)
	if err != nil {
		s.logger.Printf("list outbox failed: %v", err)
		WriteError(w, http.StatusInternalServerError, "failed to list outbox")
		return
	}
	responses := make([]outboxResponse, 0, len(items))
	for _, item := range items {
		responses = append(responses, outboxResponse{
			ID:        item.ID,
			Name:      item.Name,
			Size:      item.Size,
			CreatedAt: item.CreatedAt,
			Once:      item.Once,
			Acked:     item.AckedAt != nil,
		})
	}
	WriteJSON(w, http.StatusOK, responses)
}

func (s *Server) handleOutboxIDGet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	f, meta, err := store.OutboxOpen(s.cfg.OutboxDir, id, s.cfg.OutboxTTL.Duration)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			WriteError(w, http.StatusNotFound, "not found")
			return
		}
		s.logger.Printf("open outbox %s failed: %v", id, err)
		WriteError(w, http.StatusInternalServerError, "failed to open outbox item")
		return
	}
	defer func() { _ = f.Close() }()

	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(meta.Name))
	s.logger.Printf("serving outbox %s (%s, %d bytes)", id, meta.Name, meta.Size)
	http.ServeContent(w, r, meta.Name, meta.CreatedAt, f)
}

func (s *Server) handleOutboxIDAck(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	status, err := store.OutboxAck(s.cfg.OutboxDir, id, s.cfg.DeleteOnPull, s.cfg.OutboxTTL.Duration)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			WriteError(w, http.StatusNotFound, "not found")
			return
		}
		s.logger.Printf("ack outbox %s failed: %v", id, err)
		WriteError(w, http.StatusInternalServerError, "failed to ack outbox item")
		return
	}
	s.logger.Printf("outbox %s %s", id, status)
	WriteJSON(w, http.StatusOK, map[string]string{"status": status})
}
