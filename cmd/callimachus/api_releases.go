package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/t0ggl/callimachus/internal/uuid"
	"github.com/t0ggl/callimachus/pkg/config"
	"github.com/t0ggl/callimachus/pkg/downloaders"
	"github.com/t0ggl/callimachus/pkg/indexers"
)

func (s *Server) prowlarrClient(r *http.Request) (*indexers.ProwlarrClient, error) {
	cfg, err := config.Load(r.Context(), s.db, s.baseOverrides)
	if err != nil {
		return nil, err
	}
	return indexers.NewProwlarrClient(cfg.Settings.ProwlarrURL, cfg.Settings.ProwlarrAPIKey, s.prowlarrHTTPClient), nil
}

func (s *Server) handleSearchReleases(w http.ResponseWriter, r *http.Request) {
	reg, err := s.acquisitionProviders(r.Context())
	if err != nil || len(reg.Providers()) == 0 {
		http.Error(w, "Configure an acquisition provider in Settings", http.StatusServiceUnavailable)
		return
	}
	slog.DebugContext(r.Context(), "manual acquisition search started")
	releases, err := reg.Search(r.Context(), indexers.SearchRequest{Query: r.URL.Query().Get("query")})
	if err != nil {
		slog.WarnContext(r.Context(), "manual acquisition search failed")
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	slog.DebugContext(r.Context(), "manual acquisition search completed", "releases", len(releases))
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(releases)
}

func (s *Server) handleGrabRelease(w http.ResponseWriter, r *http.Request) {
	var release indexers.Release
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&release); err != nil || !release.Valid() {
		http.Error(w, "Select a search result with a provider, release ID, and title", http.StatusBadRequest)
		return
	}
	reg, err := s.acquisitionProviders(r.Context())
	if err != nil || len(reg.Providers()) == 0 {
		http.Error(w, "Configure an acquisition provider in Settings", http.StatusServiceUnavailable)
		return
	}
	resolved, err := config.Load(r.Context(), s.db, s.baseOverrides)
	if err != nil {
		http.Error(w, "Unable to resolve quality profile", http.StatusInternalServerError)
		return
	}
	profile := resolved.Settings.ToQualityProfile()
	if ok, reason := profile.EvaluateRelease(downloaders.ReleaseCandidate{Title: release.Title, Size: release.Size, Categories: release.Categories}); !ok {
		http.Error(w, reason, http.StatusBadRequest)
		return
	}
	// Persist before dispatch so a database failure cannot lose a successful grab.
	id := uuid.NewString()
	clientID := cmp.Or(strings.TrimSpace(release.Provider), "unknown")
	_, err = s.db.ExecContext(r.Context(), `INSERT INTO download_queue (id, client_id, download_client_task_id, title, protocol, size_bytes, status) VALUES (?, ?, ?, ?, ?, ?, 'dispatching')`,
		id, clientID, release.DownloadTaskID(), release.Title, release.Protocol, release.Size)
	if err != nil {
		http.Error(w, "Unable to queue release", http.StatusInternalServerError)
		return
	}
	slog.InfoContext(r.Context(), "requesting manual acquisition grab", "queue_id", id, "provider", clientID)
	if err := reg.Grab(r.Context(), release); err != nil {
		slog.WarnContext(r.Context(), "manual acquisition grab failed", "queue_id", id, "provider", clientID)
		_, _ = s.db.ExecContext(r.Context(), `UPDATE download_queue SET status = 'failed', error_message = ? WHERE id = ? AND status = 'dispatching'`, err.Error(), id)
		if errors.Is(err, indexers.ErrProviderNotConfigured) {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if _, err := s.db.ExecContext(r.Context(), `UPDATE download_queue SET status = 'queued' WHERE id = ? AND status = 'dispatching'`, id); err != nil {
		http.Error(w, "Release dispatched but queue update failed", http.StatusInternalServerError)
		return
	}
	slog.InfoContext(r.Context(), "manual acquisition dispatched", "queue_id", id, "provider", clientID)
	w.WriteHeader(http.StatusAccepted)
}
