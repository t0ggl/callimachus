package requests

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/t0ggl/callimachus/pkg/auth"
	"github.com/t0ggl/callimachus/pkg/indexers"
	"github.com/t0ggl/callimachus/pkg/testutil"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestScoreCandidate(t *testing.T) {
	c := ScoreCandidate(
		indexers.Release{Title: "Book EPUB 2024", Seeders: 10, Verified: true},
		2024,
		FormatEPUB,
		Evaluation{Format: "epub", EbookPreferences: []string{"EPUB", "PDF"}},
	)
	if c.Score != 75 || c.Format != "epub" || c.Breakdown["format"] != 30 || c.Breakdown["seeders"] != 20 {
		t.Fatalf("%+v", c)
	}
	if c := ScoreCandidate(indexers.Release{Title: "Book"}, 0, "", Evaluation{}); c.Score != 0 {
		t.Fatal(c)
	}
	c = ScoreCandidate(
		indexers.Release{Title: "Book PDF", Seeders: 9},
		0,
		FormatEPUB,
		Evaluation{Format: "pdf", EbookPreferences: []string{"EPUB", "PDF"}},
	)
	if c.Score != 35 || c.Breakdown["format"] != 25 || c.Breakdown["seeders"] != 10 {
		t.Fatal(c)
	}
	for _, proto := range []string{"usenet", "Usenet", "newznab"} {
		usenet := ScoreCandidate(
			indexers.Release{Title: "Book EPUB", Protocol: proto, Seeders: 0},
			0,
			FormatEPUB,
			Evaluation{Format: "epub", EbookPreferences: []string{"EPUB", "PDF"}},
		)
		if usenet.Score != 50 || usenet.Breakdown["usenet"] != 20 {
			t.Fatalf("protocol %q: expected score 50 with usenet=+20, got %+v", proto, usenet)
		}
		if _, hasSeeders := usenet.Breakdown["seeders"]; hasSeeders {
			t.Fatalf("protocol %q: unexpected seeders key in breakdown: %+v", proto, usenet.Breakdown)
		}
	}
}

func TestScoreCandidate_FormatPreferencesAndExclusions(t *testing.T) {
	prefs := []string{"epub", "azw3", "mobi", "pdf", "cbr", "cbz"}
	var prev int
	for i, fmtName := range prefs {
		c := ScoreCandidate(
			indexers.Release{Title: "Single Book " + fmtName},
			0,
			FormatEPUB,
			Evaluation{Format: fmtName, EbookPreferences: prefs},
		)
		if i > 0 && c.Breakdown["format"] >= prev {
			t.Fatalf("format %s (%d) should score strictly lower than previous preference (%d)", fmtName, c.Breakdown["format"], prev)
		}
		prev = c.Breakdown["format"]
	}

	// Reordering preferences changes scores accordingly.
	reordered := []string{"pdf", "epub"}
	pdfCand := ScoreCandidate(indexers.Release{Title: "Book PDF"}, 0, FormatEPUB, Evaluation{Format: "pdf", EbookPreferences: reordered})
	epubCand := ScoreCandidate(indexers.Release{Title: "Book EPUB"}, 0, FormatEPUB, Evaluation{Format: "epub", EbookPreferences: reordered})
	if pdfCand.Breakdown["format"] <= epubCand.Breakdown["format"] {
		t.Fatalf("reordered preference did not raise PDF (%d) above EPUB (%d)", pdfCand.Breakdown["format"], epubCand.Breakdown["format"])
	}

	// Disabled format gets format: -1000 only — no positive format points and no "quality" key.
	disabled := ScoreCandidate(
		indexers.Release{Title: "Book AZW3", Seeders: 20},
		0,
		FormatEPUB,
		Evaluation{
			Format:           "azw3",
			EbookPreferences: []string{"epub"},
			Exclusions:       map[string]string{"format": `format "azw3" not allowed`},
		},
	)
	if disabled.Breakdown["format"] != -1000 {
		t.Fatalf("disabled format should score format=-1000, got %+v", disabled.Breakdown)
	}
	if _, hasQuality := disabled.Breakdown["quality"]; hasQuality {
		t.Fatalf("unexpected generic quality key in breakdown: %+v", disabled.Breakdown)
	}

	// Audiobook preference: M4B scores higher than MP3.
	m4b := ScoreCandidate(indexers.Release{Title: "Book M4B"}, 0, FormatM4B, Evaluation{Format: "m4b"})
	mp3 := ScoreCandidate(indexers.Release{Title: "Book MP3"}, 0, FormatM4B, Evaluation{Format: "mp3"})
	if m4b.Breakdown["format"] <= mp3.Breakdown["format"] {
		t.Fatalf("M4B (%d) should score higher than MP3 (%d)", m4b.Breakdown["format"], mp3.Breakdown["format"])
	}

	// Multi-book release is marked down under multi-book and excluded.
	multi := ScoreCandidate(
		indexers.Release{Title: "Philip.Pullman-His.Dark.Materials.01-03.His.Dark.Materials.(The.Golden.Compass.EPUB", Seeders: 50},
		0,
		FormatEPUB,
		Evaluation{Format: "epub", EbookPreferences: []string{"epub"}},
	)
	if multi.Breakdown["multi-book"] != -1000 || !multi.IsExcluded() || multi.Score >= 0 {
		t.Fatalf("multi-book release not excluded: %+v", multi)
	}

	// Unknown format leaves the format breakdown blank (not negative) for both eBook and audiobook requests.
	for _, reqFmt := range []string{FormatEPUB, FormatM4B, FormatBoth} {
		unknown := ScoreCandidate(
			indexers.Release{Title: "Single Book Without Format", Seeders: 10},
			0,
			reqFmt,
			Evaluation{EbookPreferences: []string{"epub", "pdf"}},
		)
		if _, hasFormat := unknown.Breakdown["format"]; hasFormat {
			t.Fatalf("unknown format for %s request should omit format score, got %+v", reqFmt, unknown.Breakdown)
		}
		if unknown.IsExcluded() || unknown.Score != 20 {
			t.Fatalf("unknown format for %s request should not be excluded, got %+v", reqFmt, unknown)
		}
	}

	// Definite format mismatches still score format=-1000.
	audioForEbook := ScoreCandidate(
		indexers.Release{Title: "Book M4B", Seeders: 20},
		0,
		FormatEPUB,
		Evaluation{Format: "m4b", EbookPreferences: []string{"epub"}},
	)
	if audioForEbook.Breakdown["format"] != -1000 || !audioForEbook.IsExcluded() {
		t.Fatalf("m4b for epub request should score format=-1000, got %+v", audioForEbook)
	}
	ebookForAudio := ScoreCandidate(
		indexers.Release{Title: "Book EPUB", Seeders: 20},
		0,
		FormatM4B,
		Evaluation{Format: "epub", EbookPreferences: []string{"epub"}},
	)
	if ebookForAudio.Breakdown["format"] != -1000 || !ebookForAudio.IsExcluded() {
		t.Fatalf("epub for m4b request should score format=-1000, got %+v", ebookForAudio)
	}
}

func acquisitionFixture(t *testing.T) (*Acquisition, int64, *int, *int) {
	t.Helper()
	db := testutil.NewTestDB(t)
	if _, err := db.Exec(`INSERT INTO users(id,username,email,role,auth_source) VALUES('reader','reader','reader@example.test','requester','local')`); err != nil {
		t.Fatal(err)
	}
	svc := NewRequestService(db)
	r, err := svc.SubmitRequest(context.Background(), CreateRequestInput{UserID: "reader", Title: "Book", Author: "Author", Format: "epub"})
	if err != nil {
		t.Fatal(err)
	}
	searches, grabs := 0, 0
	provider := &indexers.FuncProvider{
		ProviderName: "mock",
		SearchFunc: func(context.Context, indexers.SearchRequest) ([]indexers.Release, error) {
			searches++
			out := []indexers.Release{}
			for i := 0; i < 5; i++ {
				out = append(out, indexers.Release{Provider: "mock", ID: fmt.Sprintf("1:%d", i), TaskID: fmt.Sprint(i), Title: "Book EPUB", Seeders: i + 1})
			}
			return out, nil
		},
		GrabFunc: func(context.Context, indexers.Release) error { grabs++; return nil },
	}
	a := &Acquisition{
		DB:       db,
		Provider: provider,
		Evaluate: func(context.Context, indexers.Release, string) (Evaluation, error) {
			return Evaluation{Format: "epub", EbookPreferences: []string{"EPUB"}}, nil
		},
	}
	return a, r.ID, &searches, &grabs
}
func mustExec(t *testing.T, a *Acquisition, q string, args ...any) {
	t.Helper()
	if _, err := a.DB.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}
func TestFallbackCeilingAndPermanentPenalty(t *testing.T) {
	a, id, _, grabs := acquisitionFixture(t)
	ctx := context.Background()
	a.Provider.(*indexers.FuncProvider).GrabFunc = func(context.Context, indexers.Release) error { *grabs++; return fmt.Errorf("failed") }
	if err := a.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if *grabs != 3 {
		t.Fatalf("attempts %d", *grabs)
	}
	var status string
	a.DB.QueryRow(`SELECT status FROM book_requests WHERE id=?`, id).Scan(&status)
	if status != "error" {
		t.Fatal(status)
	}
	if err := a.Refresh(ctx, id); err != nil {
		t.Fatal(err)
	}
	cs, err := a.Candidates(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	failed := 0
	for _, c := range cs {
		if c.Penalty == -100 {
			if c.Score >= 0 {
				t.Fatalf("failed release score must be negative: %+v", c)
			}
			failed++
		}
	}
	if failed != 3 {
		t.Fatalf("penalties %d", failed)
	}
	if err := a.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if *grabs != 3 {
		t.Fatal("retried exhausted request")
	}
}
func TestAsyncFailureAndSuccessRetention(t *testing.T) {
	a, id, _, grabs := acquisitionFixture(t)
	ctx := context.Background()
	if err := a.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	mustExec(t, a, `UPDATE download_queue SET status='failed'`)
	// Reconstruct the engine to ensure the ceiling and exclusions survive restarts.
	b := &Acquisition{DB: a.DB, Provider: a.Provider, Evaluate: a.Evaluate}
	if err := b.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if *grabs != 2 {
		t.Fatal(*grabs)
	}
	mustExec(t, a, `UPDATE download_queue SET status='completed' WHERE status='queued'`)
	if err := b.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.Purge(ctx); err != nil {
		t.Fatal(err)
	}
	cs, _ := a.Candidates(ctx, id)
	if len(cs) != 5 {
		t.Fatal("early eviction")
	}
	mustExec(t, a, `UPDATE book_requests SET completed_at=datetime('now','-29 days') WHERE id=?`, id)
	if err := a.Purge(ctx); err != nil {
		t.Fatal(err)
	}
	cs, _ = a.Candidates(ctx, id)
	if len(cs) != 5 {
		t.Fatal("29 day eviction")
	}
	mustExec(t, a, `UPDATE book_requests SET completed_at=datetime('now','-30 days') WHERE id=?`, id)
	if err := a.Purge(ctx); err != nil {
		t.Fatal(err)
	}
	cs, _ = a.Candidates(ctx, id)
	if len(cs) != 0 {
		t.Fatal("cache retained")
	}
	var failures int
	a.DB.QueryRow(`SELECT count(*) FROM failed_releases`).Scan(&failures)
	if failures != 1 {
		t.Fatal("failure tombstones lost")
	}
}
func TestNoPositiveCandidatesDailyRecheck(t *testing.T) {
	a, id, searches, grabs := acquisitionFixture(t)
	ctx := context.Background()
	a.Evaluate = func(context.Context, indexers.Release, string) (Evaluation, error) {
		return Evaluation{Exclusions: map[string]string{"format": "not allowed"}}, nil
	}
	for i := 0; i < 2; i++ {
		if err := a.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if *searches != 1 || *grabs != 0 {
		t.Fatalf("searches=%d grabs=%d", *searches, *grabs)
	}
	mustExec(t, a, `UPDATE book_requests SET searched_at=datetime('now','-1 day') WHERE id=?`, id)
	if err := a.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if *searches != 2 {
		t.Fatal(*searches)
	}
}

func TestManualOverrideAndCandidateAuthorization(t *testing.T) {
	a, id, _, grabs := acquisitionFixture(t)
	ctx := context.Background()
	if err := a.Refresh(ctx, id); err != nil {
		t.Fatal(err)
	}
	cs, _ := a.Candidates(ctx, id)
	key := cs[0].Key
	if err := a.fail(ctx, key); err != nil {
		t.Fatal(err)
	}
	mustExec(t, a, `UPDATE book_requests SET status='error' WHERE id=?`, id)
	if err := a.Download(ctx, id, key); err != nil {
		t.Fatal(err)
	}
	if *grabs != 1 {
		t.Fatal("manual override failed")
	}
	if err := a.Download(ctx, id, key); err == nil {
		t.Fatal("duplicate concurrent dispatch")
	}
	svc := NewRequestService(a.DB)
	h := NewHandler(HandlerConfig{Service: svc, DB: a.DB, Acquisition: a})
	t.Cleanup(h.sessionMgr.Close)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	for _, tc := range []struct {
		user string
		role string
		code int
	}{{"other", auth.RoleRequester, 403}, {"reader", auth.RoleRequester, 200}, {"other", auth.RoleCurator, 200}} {
		r := httptest.NewRequest("GET", fmt.Sprintf("/api/requests/%d/candidates", id), nil)
		r = r.WithContext(auth.ContextWithUser(ctx, &auth.User{ID: tc.user, Role: tc.role}))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != tc.code {
			t.Fatalf("%s: %d %s", tc.user, w.Code, w.Body.String())
		}
	}
}

func TestHighestPositiveCandidateWins(t *testing.T) {
	a, id, _, grabs := acquisitionFixture(t)
	fp := a.Provider.(*indexers.FuncProvider)
	fp.SearchFunc = func(context.Context, indexers.SearchRequest) ([]indexers.Release, error) {
		return []indexers.Release{
			{ID: "1:low", TaskID: "low", Title: "Book EPUB"},
			{ID: "1:best", TaskID: "best", Title: "Book EPUB", Seeders: 100, Verified: true},
			{ID: "1:excluded", TaskID: "excluded", Title: "foreign EPUB", Seeders: 200},
		}, nil
	}
	a.Evaluate = func(_ context.Context, r indexers.Release, _ string) (Evaluation, error) {
		if r.TaskID == "excluded" {
			return Evaluation{Format: "epub", EbookPreferences: []string{"EPUB"}, Exclusions: map[string]string{"language": "foreign"}}, nil
		}
		return Evaluation{Format: "epub", EbookPreferences: []string{"EPUB"}}, nil
	}
	fp.GrabFunc = func(_ context.Context, r indexers.Release) error {
		*grabs++
		if r.TaskID != "best" {
			t.Fatalf("selected %s", r.TaskID)
		}
		return nil
	}
	if err := a.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if *grabs != 1 {
		t.Fatal(*grabs)
	}
	cs, err := a.Candidates(context.Background(), id)
	if err != nil || len(cs) != 3 {
		t.Fatalf("%+v %v", cs, err)
	}
	if cs[2].Score >= 0 {
		t.Fatal("quality exclusion not scored")
	}
}

func TestFailurePenaltyMakesMaximumScoreNegative(t *testing.T) {
	a, id, _, _ := acquisitionFixture(t)
	ctx := context.Background()
	mustExec(t, a, `UPDATE book_requests SET year=2024 WHERE id=?`, id)
	a.Provider.(*indexers.FuncProvider).SearchFunc = func(context.Context, indexers.SearchRequest) ([]indexers.Release, error) {
		return []indexers.Release{{ID: "1:max", TaskID: "max", Title: "Book EPUB 2024", Seeders: 50, Verified: true}}, nil
	}
	if err := a.Refresh(ctx, id); err != nil {
		t.Fatal(err)
	}
	mustExec(t, a, `INSERT INTO failed_releases(release_key,penalty) VALUES('1:max',-50)`)
	if err := a.fail(ctx, "1:max"); err != nil {
		t.Fatal(err)
	}
	cs, err := a.Candidates(ctx, id)
	if err != nil || len(cs) != 1 || cs[0].Penalty != -100 || cs[0].Score != -25 {
		t.Fatalf("maximum-score failure: %+v %v", cs, err)
	}
}

func TestManualDownloadOverridesExclusionsWhileAutoRequiresPositiveScore(t *testing.T) {
	a, id, _, grabs := acquisitionFixture(t)
	ctx := context.Background()
	fp := a.Provider.(*indexers.FuncProvider)
	fp.SearchFunc = func(context.Context, indexers.SearchRequest) ([]indexers.Release, error) {
		return []indexers.Release{
			{ID: "1:excluded", TaskID: "excluded", Title: "Book AZW3 Oversized", Size: 200 * 1024 * 1024, Seeders: 10},
			{ID: "1:zero", TaskID: "zero", Title: "Book Unknown"},
		}, nil
	}
	a.Evaluate = func(_ context.Context, r indexers.Release, _ string) (Evaluation, error) {
		if r.TaskID == "excluded" {
			return Evaluation{
				Format:           "azw3",
				EbookPreferences: []string{"epub"},
				Exclusions: map[string]string{
					"format": `format "azw3" not allowed`,
					"size":   "release exceeds max size",
				},
			}, nil
		}
		return Evaluation{EbookPreferences: []string{"epub"}}, nil
	}
	var grabbed string
	fp.GrabFunc = func(_ context.Context, r indexers.Release) error {
		*grabs++
		grabbed = r.TaskID
		return nil
	}

	// Automatic acquisition skips both zero-score and excluded (negative-score) candidates.
	if err := a.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if *grabs != 0 {
		t.Fatalf("automatic acquisition should not grab non-positive candidates, got %d grabs", *grabs)
	}

	// Manual download overrides exclusions (e.g. format, size) and dispatches the selected candidate.
	if err := a.Download(ctx, id, "1:excluded"); err != nil {
		t.Fatalf("manual download of excluded candidate failed: %v", err)
	}
	if *grabs != 1 || grabbed != "excluded" {
		t.Fatalf("expected manual grab of excluded candidate, got grabs=%d task=%q", *grabs, grabbed)
	}
}

func TestDownloadRetriesExpiredReleaseAfterRefresh(t *testing.T) {
	t.Run("succeeds on retry when same id is still present and refreshes list", func(t *testing.T) {
		a, id, searches, grabs := acquisitionFixture(t)
		ctx := context.Background()
		fp := a.Provider.(*indexers.FuncProvider)
		fp.SearchFunc = func(context.Context, indexers.SearchRequest) ([]indexers.Release, error) {
			*searches++
			if *searches == 1 {
				return []indexers.Release{
					{ID: "1:g1", TaskID: "g1", Title: "Book EPUB", Seeders: 10},
				}, nil
			}
			return []indexers.Release{
				{ID: "1:g1", TaskID: "g1", Title: "Book EPUB", Seeders: 25},
				{ID: "1:g2", TaskID: "g2", Title: "Book EPUB New", Seeders: 50},
			}, nil
		}
		fp.GrabFunc = func(_ context.Context, r indexers.Release) error {
			*grabs++
			if *grabs == 1 {
				return fmt.Errorf("source grab: HTTP 404: %w", indexers.ErrReleaseExpired)
			}
			if r.TaskID != "g1" {
				t.Fatalf("expected retry with task g1, got %q", r.TaskID)
			}
			return nil
		}

		if err := a.Refresh(ctx, id); err != nil {
			t.Fatal(err)
		}

		svc := NewRequestService(a.DB)
		h := NewHandler(HandlerConfig{Service: svc, DB: a.DB, Acquisition: a})
		t.Cleanup(h.sessionMgr.Close)
		mux := http.NewServeMux()
		h.RegisterRoutes(mux)

		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/requests/%d/download", id), bytes.NewBufferString(`{"key":"1:g1"}`))
		req = req.WithContext(auth.ContextWithUser(ctx, &auth.User{ID: "reader", Role: auth.RoleRequester}))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 after automatic retry, got %d: %s", w.Code, w.Body.String())
		}
		if *searches != 2 || *grabs != 2 {
			t.Fatalf("expected 2 searches and 2 grabs, got searches=%d grabs=%d", *searches, *grabs)
		}
		var refreshed []Candidate
		if err := json.Unmarshal(w.Body.Bytes(), &refreshed); err != nil {
			t.Fatal(err)
		}
		if len(refreshed) != 2 {
			t.Fatalf("expected 2 refreshed candidates, got %+v", refreshed)
		}
	})

	t.Run("returns meaningful error and refreshed candidates when release disappears or still 404s", func(t *testing.T) {
		for _, tc := range []struct {
			name            string
			secondSearch    []indexers.Release
			wantGrabs       int
			wantCandidateID string
		}{
			{
				name: "missing from refreshed search",
				secondSearch: []indexers.Release{
					{ID: "1:g-new", TaskID: "g-new", Title: "Book EPUB Fresh", Seeders: 40},
				},
				wantGrabs:       1,
				wantCandidateID: "1:g-new",
			},
			{
				name: "present in refreshed search but grab still 404s",
				secondSearch: []indexers.Release{
					{ID: "1:g1", TaskID: "g1", Title: "Book EPUB", Seeders: 10},
					{ID: "1:g-new", TaskID: "g-new", Title: "Book EPUB Fresh", Seeders: 40},
				},
				wantGrabs:       2,
				wantCandidateID: "1:g-new",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				a, id, searches, grabs := acquisitionFixture(t)
				ctx := context.Background()
				fp := a.Provider.(*indexers.FuncProvider)
				fp.SearchFunc = func(context.Context, indexers.SearchRequest) ([]indexers.Release, error) {
					*searches++
					if *searches == 1 {
						return []indexers.Release{
							{ID: "1:g1", TaskID: "g1", Title: "Book EPUB", Seeders: 10},
						}, nil
					}
					return tc.secondSearch, nil
				}
				fp.GrabFunc = func(_ context.Context, r indexers.Release) error {
					*grabs++
					if r.TaskID == "g1" {
						return fmt.Errorf("source grab: HTTP 404: %w", indexers.ErrReleaseExpired)
					}
					return nil
				}

				if err := a.Refresh(ctx, id); err != nil {
					t.Fatal(err)
				}

				svc := NewRequestService(a.DB)
				h := NewHandler(HandlerConfig{Service: svc, DB: a.DB, Acquisition: a})
				t.Cleanup(h.sessionMgr.Close)
				mux := http.NewServeMux()
				h.RegisterRoutes(mux)

				req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/requests/%d/download", id), bytes.NewBufferString(`{"key":"1:g1"}`))
				req = req.WithContext(auth.ContextWithUser(ctx, &auth.User{ID: "reader", Role: auth.RoleRequester}))
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, req)

				if w.Code != http.StatusNotFound {
					t.Fatalf("expected 404 when release cannot be found after refresh, got %d: %s", w.Code, w.Body.String())
				}
				if *searches != 2 || *grabs != tc.wantGrabs {
					t.Fatalf("expected 2 searches and %d grabs, got searches=%d grabs=%d", tc.wantGrabs, *searches, *grabs)
				}

				var body struct {
					Error      string      `json:"error"`
					Candidates []Candidate `json:"candidates"`
				}
				if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(strings.ToLower(body.Error), "could not find the requested download") {
					t.Fatalf("unexpected error message: %q", body.Error)
				}
				foundNew := false
				for _, c := range body.Candidates {
					if c.Key == tc.wantCandidateID {
						foundNew = true
					}
				}
				if !foundNew {
					t.Fatalf("expected refreshed candidate %s in error response, got %+v", tc.wantCandidateID, body.Candidates)
				}

				// Request status must be restored so the user can immediately download from the refreshed list.
				if err := a.Download(ctx, id, tc.wantCandidateID); err != nil {
					t.Fatalf("subsequent download of refreshed candidate failed: %v", err)
				}
			})
		}
	})
}

func TestDownloadDoesNotRetryNon404Errors(t *testing.T) {
	a, id, searches, grabs := acquisitionFixture(t)
	ctx := context.Background()
	if err := a.Refresh(ctx, id); err != nil {
		t.Fatal(err)
	}
	a.Provider.(*indexers.FuncProvider).GrabFunc = func(context.Context, indexers.Release) error {
		*grabs++
		return errors.New("source grab: HTTP 500")
	}
	if err := a.Download(ctx, id, "1:0"); err == nil {
		t.Fatal("expected grab error")
	}
	if *searches != 1 || *grabs != 1 {
		t.Fatalf("non-404 error must not trigger search retry: searches=%d grabs=%d", *searches, *grabs)
	}
}

func TestDownloadReturnsActiveStatusAndConflictOnDuplicate(t *testing.T) {
	a, id, _, _ := acquisitionFixture(t)
	ctx := context.Background()
	if err := a.Refresh(ctx, id); err != nil {
		t.Fatal(err)
	}

	svc := NewRequestService(a.DB)
	h := NewHandler(HandlerConfig{Service: svc, DB: a.DB, Acquisition: a})
	t.Cleanup(h.sessionMgr.Close)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)

	req1 := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/requests/%d/download", id), bytes.NewBufferString(`{"key":"1:0"}`))
	req1 = req1.WithContext(auth.ContextWithUser(ctx, &auth.User{ID: "reader", Role: auth.RoleRequester}))
	w1 := httptest.NewRecorder()
	mux.ServeHTTP(w1, req1)
	if w1.Code != http.StatusOK {
		t.Fatalf("expected 200 on first download, got %d: %s", w1.Code, w1.Body.String())
	}
	var candidates []Candidate
	if err := json.Unmarshal(w1.Body.Bytes(), &candidates); err != nil {
		t.Fatal(err)
	}
	if len(candidates) == 0 || candidates[0].Status != "queued" {
		t.Fatalf("expected downloaded candidate to have status 'queued', got %+v", candidates)
	}

	req2 := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/requests/%d/download", id), bytes.NewBufferString(`{"key":"1:0"}`))
	req2 = req2.WithContext(auth.ContextWithUser(ctx, &auth.User{ID: "reader", Role: auth.RoleRequester}))
	w2 := httptest.NewRecorder()
	mux.ServeHTTP(w2, req2)
	if w2.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on duplicate download, got %d: %s", w2.Code, w2.Body.String())
	}
	var conflictBody struct {
		Error      string      `json:"error"`
		Candidates []Candidate `json:"candidates"`
	}
	if err := json.Unmarshal(w2.Body.Bytes(), &conflictBody); err != nil {
		t.Fatal(err)
	}
	if conflictBody.Error != ErrDownloadActive.Error() {
		t.Fatalf("expected error %q, got %q", ErrDownloadActive.Error(), conflictBody.Error)
	}
	if len(conflictBody.Candidates) == 0 || conflictBody.Candidates[0].Status != "queued" {
		t.Fatalf("expected conflict response to include active candidate status, got %+v", conflictBody.Candidates)
	}
}

func TestInvalidCachedCandidatesAreEvicted(t *testing.T) {
	a, id, searches, grabs := acquisitionFixture(t)
	ctx := context.Background()

	// Seed legacy / invalid cached candidates (missing provider/id and incompatible categories shape)
	// and mark the request as recently searched.
	mustExec(t, a, `UPDATE book_requests SET searched_at=CURRENT_TIMESTAMP WHERE id=?`, id)
	mustExec(t, a, `INSERT INTO acquisition_candidates(request_id,release_key,release_json,score_json,score,format) VALUES
		(?,'legacy-1','{"guid":"g1","indexerId":1,"title":"Book EPUB","categories":[{"id":7020}]}','{}',30,'epub'),
		(?,'missing-provider','{"id":"1:g2","title":"Book EPUB"}','{}',20,'epub')`, id, id)

	cs, err := a.Candidates(ctx, id)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if len(cs) != 0 {
		t.Fatalf("expected invalid cached candidates to be evicted, got %+v", cs)
	}

	var remaining int
	if err := a.DB.QueryRow(`SELECT COUNT(*) FROM acquisition_candidates WHERE request_id=?`, id).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("expected 0 rows in acquisition_candidates, got %d (err=%v)", remaining, err)
	}
	var searchedAt *string
	if err := a.DB.QueryRow(`SELECT searched_at FROM book_requests WHERE id=?`, id).Scan(&searchedAt); err != nil || searchedAt != nil {
		t.Fatalf("expected searched_at to be cleared after cache eviction, got %v (err=%v)", searchedAt, err)
	}

	// Next Tick treats it as a cache miss, searches, and dispatches a fresh valid candidate.
	if err := a.Tick(ctx); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if *searches != 1 || *grabs != 1 {
		t.Fatalf("expected fresh search & grab after eviction, got searches=%d grabs=%d", *searches, *grabs)
	}
}
