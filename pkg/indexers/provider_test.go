package indexers_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/t0ggl/callimachus/pkg/indexers"
	"github.com/t0ggl/callimachus/pkg/testutil"
)

func TestRegistry_SearchFanOutAndGrabRouting(t *testing.T) {
	ctx := context.Background()
	var grabbedBy string
	var grabbedID string

	p1 := indexers.FuncProvider{
		ProviderName: "source-a",
		SearchFunc: func(_ context.Context, req indexers.SearchRequest) ([]indexers.Release, error) {
			return []indexers.Release{{ID: "a-1", Title: req.Query + " EPUB", Protocol: "torrent"}}, nil
		},
		GrabFunc: func(_ context.Context, rel indexers.Release) error {
			grabbedBy, grabbedID = "source-a", rel.ID
			return nil
		},
	}
	p2 := indexers.FuncProvider{
		ProviderName: "source-b",
		SearchFunc: func(_ context.Context, req indexers.SearchRequest) ([]indexers.Release, error) {
			return []indexers.Release{{ID: "b-2", Title: req.Query + " M4B", Protocol: "usenet"}}, nil
		},
		GrabFunc: func(_ context.Context, rel indexers.Release) error {
			grabbedBy, grabbedID = "source-b", rel.ID
			return nil
		},
	}

	reg := indexers.NewRegistry(p1, p2)
	releases, err := reg.Search(ctx, indexers.SearchRequest{Query: "Dune", Format: "both"})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(releases) != 2 {
		t.Fatalf("got %d releases, want 2", len(releases))
	}
	if releases[0].Provider != "source-a" || releases[1].Provider != "source-b" {
		t.Fatalf("unexpected provider tags: %+v", releases)
	}

	if err := reg.Grab(ctx, releases[1]); err != nil {
		t.Fatalf("Grab: %v", err)
	}
	if grabbedBy != "source-b" || grabbedID != "b-2" {
		t.Fatalf("routed to (%q, %q), want (source-b, b-2)", grabbedBy, grabbedID)
	}

	if err := reg.Grab(ctx, indexers.Release{Provider: "missing", ID: "x"}); err == nil {
		t.Fatal("expected error for unregistered provider")
	}
	if err := reg.Grab(ctx, indexers.Release{ID: "x"}); err == nil {
		t.Fatal("expected error when release provider is empty")
	}
}

func TestRegistry_PartialSearchFailureAndEmptyRegistry(t *testing.T) {
	ctx := context.Background()

	empty := indexers.NewRegistry()
	if _, err := empty.Search(ctx, indexers.SearchRequest{Query: "Dune"}); !errors.Is(err, indexers.ErrProviderNotConfigured) {
		t.Fatalf("empty Search err = %v, want ErrProviderNotConfigured", err)
	}
	if err := empty.Grab(ctx, indexers.Release{ID: "1"}); !errors.Is(err, indexers.ErrProviderNotConfigured) {
		t.Fatalf("empty Grab err = %v, want ErrProviderNotConfigured", err)
	}

	failing := indexers.FuncProvider{
		ProviderName: "broken",
		SearchFunc:   func(context.Context, indexers.SearchRequest) ([]indexers.Release, error) { return nil, errors.New("boom") },
	}
	healthy := indexers.FuncProvider{
		ProviderName: "healthy",
		SearchFunc: func(context.Context, indexers.SearchRequest) ([]indexers.Release, error) {
			return []indexers.Release{{ID: "ok-1", Title: "Dune EPUB"}}, nil
		},
	}

	reg := indexers.NewRegistry(failing, healthy)
	releases, err := reg.Search(ctx, indexers.SearchRequest{Query: "Dune"})
	if err != nil {
		t.Fatalf("expected healthy provider results despite partial failure, got err: %v", err)
	}
	if len(releases) != 1 || releases[0].ID != "ok-1" {
		t.Fatalf("unexpected releases: %+v", releases)
	}
}

func TestProwlarrProvider_ImplementsProvider(t *testing.T) {
	mt := testutil.NewMockTransport()
	mt.RegisterString("/api/v1/search?categories=7000&categories=7020&query=Dune&type=search", http.StatusOK,
		`[{"guid":"g-1","indexerId":3,"indexer":"MyAnonamouse","title":"Dune EPUB","protocol":"torrent","size":500,"seeders":10,"verified":true,"categories":[{"id":7020,"name":"Books/EBook"}]}]`, nil)
	mt.RegisterString("/api/v1/search", http.StatusOK, `{}`, nil)

	client := indexers.NewProwlarrClient("https://prowlarr.test", "secret", mt.Client())
	var provider indexers.Provider = indexers.NewProwlarrProvider(client)

	releases, err := provider.Search(context.Background(), indexers.SearchRequest{Query: "Dune", Format: "epub"})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(releases) != 1 {
		t.Fatalf("got %d releases, want 1", len(releases))
	}
	if releases[0].Provider != "prowlarr" || releases[0].Source != "prowlarr-MyAnonamouse" || releases[0].Key() != "3:g-1" || releases[0].DownloadTaskID() != "g-1" {
		t.Fatalf("unexpected release: %+v", releases[0])
	}
	if err := provider.Grab(context.Background(), releases[0]); err != nil {
		t.Fatalf("Grab: %v", err)
	}
}
