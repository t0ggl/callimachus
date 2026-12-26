package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/t0ggl/callimachus/pkg/config"
	"github.com/t0ggl/callimachus/pkg/downloaders"
	"github.com/t0ggl/callimachus/pkg/indexers"
	"github.com/t0ggl/callimachus/pkg/requests"
)

// acquisitionProviders builds the active acquisition Provider registry from live settings.
// New indexer/downloader backends register here without touching pkg/requests or pkg/downloaders.
func (s *Server) acquisitionProviders(ctx context.Context) (*indexers.Registry, error) {
	cfg, err := config.Load(ctx, s.db, s.baseOverrides)
	if err != nil {
		return nil, err
	}
	var providers []indexers.Provider
	if cfg.Settings.ProwlarrURL != "" && cfg.Settings.ProwlarrAPIKey != "" {
		client := indexers.NewProwlarrClient(cfg.Settings.ProwlarrURL, cfg.Settings.ProwlarrAPIKey, s.prowlarrHTTPClient)
		providers = append(providers, indexers.NewProwlarrProvider(client))
	}
	if cfg.Settings.AnnasArchiveEnabled {
		client := indexers.NewAnnasArchiveClient(cfg.Settings.AnnasArchiveBaseURL, cfg.Settings.AnnasArchiveAPIKey, s.annasArchiveHTTPClient)
		providers = append(providers, indexers.NewAnnasArchiveProvider(client, cfg.Settings.CompletedDownloadRoot))
	}
	return indexers.NewRegistry(providers...), nil
}

func (s *Server) newAcquisition() *requests.Acquisition {
	provider := indexers.FuncProvider{
		ProviderName: "registry",
		SearchFunc: func(ctx context.Context, req indexers.SearchRequest) ([]indexers.Release, error) {
			reg, err := s.acquisitionProviders(ctx)
			if err != nil {
				return nil, err
			}
			return reg.Search(ctx, req)
		},
		GrabFunc: func(ctx context.Context, rel indexers.Release) error {
			reg, err := s.acquisitionProviders(ctx)
			if err != nil {
				return err
			}
			return reg.Grab(ctx, rel)
		},
	}
	return &requests.Acquisition{
		DB:       s.db,
		Provider: provider,
		Evaluate: func(ctx context.Context, r indexers.Release, requestFormat string) (requests.Evaluation, error) {
			cfg, err := config.Load(ctx, s.db, s.baseOverrides)
			if err != nil {
				return requests.Evaluation{}, err
			}
			p := cfg.Settings.ToQualityProfile()
			candidate := downloaders.ReleaseCandidate{
				Title:      r.Title,
				Size:       r.Size,
				Categories: r.Categories,
			}
			switch requestFormat {
			case requests.FormatM4B:
				candidate.IsAudio = true
				p.MaxEbookSizeBytes = 0
			case requests.FormatEPUB:
				p.MaxAudiobookSizeMB = 0
			}
			detectedFormat := downloaders.DetectReleaseFormat(candidate)
			issues := p.EvaluateReleaseIssues(candidate)
			exclusions := make(map[string]string, len(issues))
			for _, issue := range issues {
				exclusions[issue.Criterion] = issue.Reason
			}
			return requests.Evaluation{
				Format:           detectedFormat,
				EbookPreferences: p.AllowedEbookPreferences(),
				AudioPreferences: []string{"m4b", "mp3"},
				Exclusions:       exclusions,
			}, nil
		},
	}
}

// Download clients can report terminal failures through an authenticated webhook.
// Completed media is still imported and marked completed by the staging monitor.
func (s *Server) handleAcquisitionFailure(w http.ResponseWriter, r *http.Request) {
	var event struct {
		QueueID string `json:"queue_id"`
		Error   string `json:"error"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&event); err != nil || event.QueueID == "" {
		http.Error(w, "Queue ID is required", 400)
		return
	}
	result, err := s.db.ExecContext(r.Context(), `UPDATE download_queue SET status='failed',error_message=?,updated_at=CURRENT_TIMESTAMP WHERE id=? AND status IN ('queued','downloading','dispatching') AND request_id IS NOT NULL`, event.Error, event.QueueID)
	if err != nil {
		http.Error(w, "Unable to record failure", 500)
		return
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		http.Error(w, "Active acquisition not found", 404)
		return
	}
	slog.WarnContext(r.Context(), "download client reported acquisition failure")
	w.WriteHeader(http.StatusAccepted)
}
