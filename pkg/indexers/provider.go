package indexers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
)

// ErrReleaseExpired indicates a provider's cached search result expired and must be refreshed before grabbing.
var ErrReleaseExpired = errors.New("release expired")

// ErrProviderNotConfigured indicates no acquisition provider is currently configured or enabled.
var ErrProviderNotConfigured = errors.New("no acquisition provider configured")

// SearchRequest describes a provider-agnostic acquisition search.
type SearchRequest struct {
	Query  string
	Format string // "", "epub", "m4b", "both"
}

// Release is a provider-agnostic candidate release returned by an acquisition Provider.
type Release struct {
	Provider   string          `json:"provider"`
	Source     string          `json:"source,omitempty"`
	ID         string          `json:"id"`
	TaskID     string          `json:"taskId,omitempty"`
	Title      string          `json:"title"`
	Protocol   string          `json:"protocol"`
	Size       int64           `json:"size"`
	Seeders    int             `json:"seeders"`
	Verified   bool            `json:"verified"`
	Categories []int           `json:"categories,omitempty"`
	Raw        json.RawMessage `json:"raw,omitempty"`
}

// Key returns the provider-scoped candidate key used for caching and tombstoning.
func (r Release) Key() string {
	return strings.TrimSpace(r.ID)
}

// Valid reports whether the release contains the required canonical fields.
func (r Release) Valid() bool {
	return strings.TrimSpace(r.Provider) != "" && r.Key() != "" && strings.TrimSpace(r.Title) != ""
}

// DownloadTaskID returns the task identifier recorded in download_queue.
func (r Release) DownloadTaskID() string {
	if id := strings.TrimSpace(r.TaskID); id != "" {
		return id
	}
	return r.Key()
}

// Provider abstracts an indexer and/or download-dispatch backend.
// Implementations must remain self-contained in their own file or subpackage
// without leaking provider-specific logic into pkg/requests or pkg/downloaders.
type Provider interface {
	Name() string
	Search(ctx context.Context, req SearchRequest) ([]Release, error)
	Grab(ctx context.Context, release Release) error
}

// FuncProvider adapts plain Search/Grab functions to the Provider interface.
type FuncProvider struct {
	ProviderName string
	SearchFunc   func(ctx context.Context, req SearchRequest) ([]Release, error)
	GrabFunc     func(ctx context.Context, release Release) error
}

func (f FuncProvider) Name() string {
	if f.ProviderName != "" {
		return f.ProviderName
	}
	return "custom"
}

func (f FuncProvider) Search(ctx context.Context, req SearchRequest) ([]Release, error) {
	if f.SearchFunc == nil {
		return nil, ErrProviderNotConfigured
	}
	return f.SearchFunc(ctx, req)
}

func (f FuncProvider) Grab(ctx context.Context, release Release) error {
	if f.GrabFunc == nil {
		return ErrProviderNotConfigured
	}
	return f.GrabFunc(ctx, release)
}

// Registry aggregates one or more acquisition Providers behind a single Provider interface.
// Search fans out across all registered providers; Grab routes each release back to its originating provider.
type Registry struct {
	providers []Provider
}

// NewRegistry creates a Registry containing the non-nil providers in registration order.
func NewRegistry(providers ...Provider) *Registry {
	filtered := make([]Provider, 0, len(providers))
	for _, p := range providers {
		if p != nil {
			filtered = append(filtered, p)
		}
	}
	return &Registry{providers: filtered}
}

func (r *Registry) Name() string { return "registry" }

// Providers returns the registered providers.
func (r *Registry) Providers() []Provider {
	out := make([]Provider, len(r.providers))
	copy(out, r.providers)
	return out
}

// Search queries all registered providers and returns their combined releases.
// If some providers fail while others succeed, healthy results are still returned.
func (r *Registry) Search(ctx context.Context, req SearchRequest) ([]Release, error) {
	if len(r.providers) == 0 {
		return nil, ErrProviderNotConfigured
	}
	var all []Release
	var firstErr error
	succeeded := 0
	for _, p := range r.providers {
		releases, err := p.Search(ctx, req)
		if err != nil {
			slog.WarnContext(ctx, "acquisition provider search failed", "provider", p.Name())
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		succeeded++
		for i := range releases {
			if strings.TrimSpace(releases[i].Provider) == "" {
				releases[i].Provider = p.Name()
			}
		}
		all = append(all, releases...)
	}
	if succeeded == 0 && firstErr != nil {
		return nil, firstErr
	}
	return all, nil
}

// Grab dispatches a release to the provider that produced it.
func (r *Registry) Grab(ctx context.Context, release Release) error {
	if len(r.providers) == 0 {
		return ErrProviderNotConfigured
	}
	target := strings.TrimSpace(release.Provider)
	for _, p := range r.providers {
		if p.Name() == target {
			return p.Grab(ctx, release)
		}
	}
	return fmt.Errorf("acquisition provider %q is not registered", target)
}
