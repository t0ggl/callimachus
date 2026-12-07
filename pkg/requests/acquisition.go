package requests

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/t0ggl/callimachus/internal/uuid"
	"github.com/t0ggl/callimachus/pkg/database"
	"github.com/t0ggl/callimachus/pkg/indexers"
	"github.com/t0ggl/callimachus/pkg/metadata"
)

var (
	errTransferFailed  = errors.New("Download dispatch failed")
	ErrReleaseNotFound = errors.New("Could not find the requested download after refreshing search results. Please try again from the updated list.")
	// ErrDownloadActive indicates a manual download was requested while another download is already active.
	ErrDownloadActive = errors.New("A download is already active for this book.")
	errURLPattern     = regexp.MustCompile(`(?i)\bhttps?://[^\s"'<>]+`)
	errSecretPattern  = regexp.MustCompile(`(?i)(api[_-]?key|token|secret|password|authorization)\s*[:=]\s*[^\s,;]+`)
)

func formatEventError(prefix string, err error) string {
	if err == nil {
		return prefix
	}
	msg := strings.TrimSpace(err.Error())
	if msg == "" {
		return prefix
	}
	msg = errURLPattern.ReplaceAllStringFunc(msg, func(raw string) string {
		u, parseErr := url.Parse(raw)
		if parseErr != nil {
			return "[redacted-url]"
		}
		u.User = nil
		u.RawQuery = ""
		u.Fragment = ""
		return u.String()
	})
	msg = errSecretPattern.ReplaceAllString(msg, "$1=[redacted]")
	msg = strings.Join(strings.Fields(msg), " ")
	if len(msg) > 300 {
		msg = msg[:297] + "..."
	}
	if prefix == "" {
		return msg
	}
	return prefix + ": " + msg
}

const exclusionPenalty = -1000

// Evaluation captures the quality-profile evaluation and ordered format
// preferences for a candidate release.
type Evaluation struct {
	Format           string
	EbookPreferences []string
	AudioPreferences []string
	Exclusions       map[string]string
}

type Candidate struct {
	Key       string           `json:"key"`
	Release   indexers.Release `json:"release"`
	Format    string           `json:"format"`
	Score     int              `json:"score"`
	Breakdown map[string]int   `json:"breakdown"`
	Penalty   int              `json:"penalty"`
	Status    string           `json:"status,omitempty"`
}

func (c Candidate) excludedCriteria() []string {
	var out []string
	for k, v := range c.Breakdown {
		if v < 0 {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// IsExcluded reports whether any hard-gate criterion marked this candidate down.
func (c Candidate) IsExcluded() bool {
	return len(c.excludedCriteria()) > 0
}

func formatPreferenceScore(index int) int {
	return max(5, 30-index*5)
}

// ScoreCandidate starts at zero and records each positive signal and each
// individual exclusion criterion in Breakdown.
func ScoreCandidate(r indexers.Release, year int, requestFormat string, eval Evaluation) Candidate {
	c := Candidate{
		Key:       r.Key(),
		Release:   r,
		Format:    strings.ToLower(strings.TrimPrefix(strings.TrimSpace(eval.Format), ".")),
		Breakdown: map[string]int{},
	}
	title := strings.ToLower(r.Title)

	audioPrefs := eval.AudioPreferences
	if len(audioPrefs) == 0 {
		audioPrefs = []string{"m4b", "mp3"}
	}

	// Fallback format detection from title when caller did not pre-detect it.
	if c.Format == "" {
		for _, f := range eval.EbookPreferences {
			lf := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(f), "."))
			if lf != "" && strings.Contains(title, lf) {
				c.Format = lf
				break
			}
		}
	}
	if c.Format == "" {
		for _, f := range audioPrefs {
			lf := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(f), "."))
			if lf != "" && strings.Contains(title, lf) {
				c.Format = lf
				break
			}
		}
	}

	// Format criterion: either excluded (-1000) or scored by settings preference order.
	_, formatExcluded := eval.Exclusions["format"]
	if formatExcluded || !formatMatchesRequest(requestFormat, c.Format) {
		c.Breakdown["format"] = exclusionPenalty
	} else if c.Format != "" {
		prefs := eval.EbookPreferences
		if c.Format == "m4b" || c.Format == "mp3" {
			prefs = audioPrefs
		}
		for i, f := range prefs {
			if strings.ToLower(strings.TrimPrefix(strings.TrimSpace(f), ".")) == c.Format {
				c.Breakdown["format"] = formatPreferenceScore(i)
				break
			}
		}
	}

	// Record each non-format exclusion criterion individually.
	for criterion := range eval.Exclusions {
		if criterion == "format" {
			continue
		}
		c.Breakdown[criterion] = exclusionPenalty
	}
	if _, already := c.Breakdown["multi-book"]; !already && metadata.IsMultiBookRelease(r.Title) {
		c.Breakdown["multi-book"] = exclusionPenalty
	}

	if isUsenetProtocol(r.Protocol) {
		c.Breakdown["usenet"] = 20
	} else if r.Seeders >= 10 {
		c.Breakdown["seeders"] = 20
	} else if r.Seeders > 0 {
		c.Breakdown["seeders"] = 10
	}
	if r.Verified {
		c.Breakdown["verified"] = 15
	}
	if year > 0 && strings.Contains(title, fmt.Sprint(year)) {
		c.Breakdown["year"] = 10
	}
	for _, v := range c.Breakdown {
		c.Score += v
	}
	return c
}

func isUsenetProtocol(protocol string) bool {
	p := strings.TrimSpace(protocol)
	return strings.EqualFold(p, "usenet") || strings.EqualFold(p, "newznab")
}

// Acquisition serializes source refresh, dispatch and reconciliation. Durable state
// makes restart recovery independent of HTTP request lifetimes.
// ponytail: one lock serializes all acquisitions; use per-request locks if source latency limits throughput.
type Acquisition struct {
	DB       *database.DB
	Provider indexers.Provider
	Evaluate func(context.Context, indexers.Release, string) (Evaluation, error)
	mu       sync.Mutex
	activeMu sync.Mutex
	activeID int64
	cancel   context.CancelFunc
}

// run serializes acquisition operations while letting dismissal interrupt active I/O.
func (a *Acquisition) run(ctx context.Context, id int64, work func(context.Context, int64) error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	a.activeMu.Lock()
	a.activeID, a.cancel = id, cancel
	a.activeMu.Unlock()
	defer func() {
		a.activeMu.Lock()
		a.cancel = nil
		a.activeMu.Unlock()
		cancel()
	}()
	err := work(ctx, id)
	if err != nil && ctx.Err() == nil && !errors.Is(err, sql.ErrNoRows) && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrDownloadActive) {
		msg := formatEventError("Acquisition failed", err)
		_, logErr := a.DB.ExecContext(ctx, `INSERT INTO request_events(request_id,kind,message)
			SELECT id,'error',?
			FROM book_requests WHERE id=? AND dismissed=0 AND COALESCE((
				SELECT kind FROM request_events WHERE request_id=book_requests.id ORDER BY id DESC LIMIT 1
			),'') NOT IN ('error','search_error')`, msg, id)
		if logErr != nil {
			return errors.Join(err, logErr)
		}
	}
	return err
}

func (a *Acquisition) Stop(id int64) {
	a.activeMu.Lock()
	defer a.activeMu.Unlock()
	if a.activeID == id && a.cancel != nil {
		a.cancel()
	}
}

func (a *Acquisition) logEvent(ctx context.Context, id int64, kind, stage, message string) error {
	_, err := a.DB.ExecContext(ctx, `INSERT INTO request_events(request_id,kind,stage,message)
		SELECT id,?,?,? FROM book_requests WHERE id=? AND dismissed=0`, kind, stage, message, id)
	return err
}

func (a *Acquisition) Candidates(ctx context.Context, id int64) ([]Candidate, error) {
	rows, err := a.DB.QueryContext(ctx, `SELECT c.release_key,c.release_json,c.score_json,c.score,c.format,COALESCE(f.penalty,0),COALESCE(q.status,'')
		FROM acquisition_candidates c
		LEFT JOIN failed_releases f USING(release_key)
		LEFT JOIN download_queue q ON q.id = c.queue_id
		WHERE c.request_id=?
		ORDER BY c.score+COALESCE(f.penalty,0) DESC,c.release_key`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Candidate{}
	var invalidKeys []string
	for rows.Next() {
		var c Candidate
		var release, score string
		if err := rows.Scan(&c.Key, &release, &score, &c.Score, &c.Format, &c.Penalty, &c.Status); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(release), &c.Release); err != nil || !c.Release.Valid() {
			invalidKeys = append(invalidKeys, c.Key)
			continue
		}
		if err := json.Unmarshal([]byte(score), &c.Breakdown); err != nil {
			invalidKeys = append(invalidKeys, c.Key)
			continue
		}
		c.Score += c.Penalty
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if len(invalidKeys) > 0 {
		for _, key := range invalidKeys {
			_, _ = a.DB.ExecContext(ctx, `DELETE FROM acquisition_candidates WHERE request_id=? AND release_key=?`, id, key)
		}
		if len(out) == 0 {
			_, _ = a.DB.ExecContext(ctx, `UPDATE book_requests SET searched_at=NULL WHERE id=?`, id)
		}
	}
	return out, nil
}

func formatMatchesRequest(requestFormat, releaseFormat string) bool {
	if releaseFormat == "" {
		return true
	}
	audio := releaseFormat == "m4b" || releaseFormat == "mp3"
	switch requestFormat {
	case FormatEPUB:
		return !audio
	case FormatM4B:
		return audio
	default:
		return true
	}
}

func (a *Acquisition) refresh(ctx context.Context, id int64) error {
	var title, author, format string
	var year int
	if err := a.DB.QueryRowContext(ctx, `SELECT title,author,format,year FROM book_requests WHERE id=? AND dismissed=0`, id).Scan(&title, &author, &format, &year); err != nil {
		return err
	}
	slog.DebugContext(ctx, "acquisition search started", "request_id", id)
	if err := a.logEvent(ctx, id, "search_started", "searching", "Querying enabled acquisition sources"); err != nil {
		return err
	}
	if a.Provider == nil {
		return indexers.ErrProviderNotConfigured
	}
	releases, err := a.Provider.Search(ctx, indexers.SearchRequest{Query: title + " " + author, Format: format})
	if err != nil {
		slog.WarnContext(ctx, "acquisition search failed", "request_id", id)
		msg := formatEventError("Indexer search failed", err) + ". Automatic searches retry in one minute."
		return errors.Join(err, a.logEvent(ctx, id, "search_error", "searching", msg))
	}
	if err := a.logEvent(ctx, id, "indexers_queried", "evaluating", fmt.Sprintf("Search returned %d releases", len(releases))); err != nil {
		return err
	}
	candidates := []Candidate{}
	invalid := 0
	for _, r := range releases {
		if strings.TrimSpace(r.Provider) == "" {
			r.Provider = a.Provider.Name()
		}
		if !r.Valid() {
			invalid++
			continue
		}
		var eval Evaluation
		if a.Evaluate != nil {
			eval, err = a.Evaluate(ctx, r, format)
			if err != nil {
				return err
			}
		}
		c := ScoreCandidate(r, year, format, eval)
		slog.DebugContext(ctx, "acquisition candidate scored", "request_id", id, "provider", r.Provider, "score", c.Score)
		candidates = append(candidates, c)
	}
	if invalid > 0 {
		if err := a.logEvent(ctx, id, "candidate_rejected", "", fmt.Sprintf("%d releases lacked a release identifier", invalid)); err != nil {
			return err
		}
	}
	tx, err := a.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Keep active queue references even if a source no longer returns that release.
	if _, err = tx.ExecContext(ctx, `DELETE FROM acquisition_candidates WHERE request_id=? AND queue_id IS NULL`, id); err != nil {
		return err
	}
	for _, c := range candidates {
		r := c.Release
		source := cmp.Or(r.Provider, "source")
		kind, message := "candidate_scored", fmt.Sprintf("%s (%s) scored %d", r.Title, source, c.Score)
		if excluded := c.excludedCriteria(); len(excluded) > 0 {
			kind, message = "candidate_rejected", fmt.Sprintf("%s (%s) excluded (%s)", r.Title, source, strings.Join(excluded, ", "))
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO request_events(request_id,kind,message)
			SELECT id,?,? FROM book_requests WHERE id=? AND dismissed=0`, kind, message, id); err != nil {
			return err
		}
		data, _ := json.Marshal(r)
		scores, _ := json.Marshal(c.Breakdown)
		if _, err = tx.ExecContext(ctx, `INSERT INTO acquisition_candidates(request_id,release_key,release_json,score_json,score,format) VALUES(?,?,?,?,?,?) ON CONFLICT(request_id,release_key) DO UPDATE SET release_json=excluded.release_json,score_json=excluded.score_json,score=excluded.score,format=excluded.format`, id, c.Key, string(data), string(scores), c.Score, c.Format); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE book_requests SET searched_at=CURRENT_TIMESTAMP WHERE id=? AND dismissed=0`, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	slog.InfoContext(ctx, "acquisition search completed", "request_id", id, "releases", len(releases), "candidates", len(candidates))
	return nil
}

func (a *Acquisition) Refresh(ctx context.Context, id int64) error {
	return a.run(ctx, id, a.refresh)
}

func (a *Acquisition) fail(ctx context.Context, key string) error {
	_, err := a.DB.ExecContext(ctx, `INSERT INTO failed_releases(release_key,penalty) VALUES(?,-100) ON CONFLICT(release_key) DO UPDATE SET penalty=-100`, key)
	return err
}

func (a *Acquisition) dispatch(ctx context.Context, id int64, requestFormat string, c Candidate, allowExcluded bool) error {
	if !allowExcluded && a.Evaluate != nil {
		eval, err := a.Evaluate(ctx, c.Release, requestFormat)
		if err != nil {
			return err
		}
		if len(eval.Exclusions) > 0 {
			reasons := make([]string, 0, len(eval.Exclusions))
			for k := range eval.Exclusions {
				reasons = append(reasons, k)
			}
			slices.Sort(reasons)
			return fmt.Errorf("release excluded (%s)", strings.Join(reasons, ", "))
		}
	}
	if a.Provider == nil {
		return indexers.ErrProviderNotConfigured
	}
	qid := uuid.NewString()
	tx, err := a.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE book_requests SET status='downloading',attempts=attempts+1,completed_at=NULL,updated_at=CURRENT_TIMESTAMP WHERE id=? AND dismissed=0`, id)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	clientID := cmp.Or(strings.TrimSpace(c.Release.Provider), "unknown")
	if _, err = tx.ExecContext(ctx, `INSERT INTO download_queue(id,client_id,request_id,download_client_task_id,title,protocol,size_bytes,status,edition_id)
		VALUES(?,?,?,?,?,?,?,'dispatching',(SELECT e.id FROM book_editions e JOIN book_requests r ON r.book_id=e.book_id WHERE r.id=? AND e.format=? LIMIT 1))`,
		qid, clientID, id, c.Release.DownloadTaskID(), c.Release.Title, c.Release.Protocol, c.Release.Size, id, c.Format); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE acquisition_candidates SET queue_id=? WHERE request_id=? AND release_key=?`, qid, id, c.Key); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	slog.InfoContext(ctx, "requesting acquisition grab", "request_id", id, "queue_id", qid, "provider", clientID)
	err = a.Provider.Grab(ctx, c.Release)
	if err != nil && errors.Is(err, indexers.ErrReleaseExpired) && ctx.Err() == nil {
		slog.InfoContext(ctx, "cached release expired; refreshing search and retrying grab", "request_id", id, "queue_id", qid, "provider", clientID)
		if _, e := a.DB.ExecContext(ctx, `UPDATE acquisition_candidates SET queue_id=NULL WHERE request_id=? AND queue_id=?`, id, qid); e != nil {
			return e
		}
		if refreshErr := a.refresh(ctx, id); refreshErr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if _, e := a.DB.ExecContext(ctx, `UPDATE download_queue SET status='failed',error_message=? WHERE id=? AND status='dispatching'`, "Acquisition source could not refresh expired release", qid); e != nil {
				return e
			}
			return fmt.Errorf("%w: %w", errTransferFailed, refreshErr)
		}
		refreshed, listErr := a.Candidates(ctx, id)
		if listErr != nil {
			return listErr
		}
		var matched *Candidate
		for i := range refreshed {
			if refreshed[i].Key == c.Key {
				matched = &refreshed[i]
				break
			}
		}
		if matched == nil || (!allowExcluded && matched.IsExcluded()) {
			slog.WarnContext(ctx, "release no longer found after search refresh", "request_id", id, "queue_id", qid, "provider", clientID)
			if _, e := a.DB.ExecContext(ctx, `UPDATE download_queue SET status='failed',error_message=? WHERE id=? AND status='dispatching'`, ErrReleaseNotFound.Error(), qid); e != nil {
				return e
			}
			return fmt.Errorf("%w: %w", errTransferFailed, ErrReleaseNotFound)
		}
		if _, e := a.DB.ExecContext(ctx, `UPDATE acquisition_candidates SET queue_id=? WHERE request_id=? AND release_key=?`, qid, id, matched.Key); e != nil {
			return e
		}
		c = *matched
		err = a.Provider.Grab(ctx, c.Release)
		if errors.Is(err, indexers.ErrReleaseExpired) {
			err = ErrReleaseNotFound
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		slog.WarnContext(ctx, "acquisition grab failed", "request_id", id, "queue_id", qid, "provider", clientID)
		queueErrMsg := "Acquisition source could not grab this release"
		if errors.Is(err, ErrReleaseNotFound) {
			queueErrMsg = ErrReleaseNotFound.Error()
		}
		if _, e := a.DB.ExecContext(ctx, `UPDATE download_queue SET status='failed',error_message=? WHERE id=? AND status='dispatching'`, queueErrMsg, qid); e != nil {
			return e
		}
		return fmt.Errorf("%w: %w", errTransferFailed, err)
	}
	_, err = a.DB.ExecContext(ctx, `UPDATE download_queue SET status='queued' WHERE id=? AND status='dispatching'`, qid)
	if err == nil {
		slog.InfoContext(ctx, "acquisition dispatched", "request_id", id, "queue_id", qid)
	}
	if err != nil {
		return err
	}
	return a.logEvent(ctx, id, "release_grabbed", "downloading", "Grabbed "+c.Release.Title)
}

func (a *Acquisition) Download(ctx context.Context, id int64, key string) error {
	return a.run(ctx, id, func(ctx context.Context, id int64) error {
		return a.download(ctx, id, key)
	})
}

func (a *Acquisition) download(ctx context.Context, id int64, key string) error {
	var status string
	if err := a.DB.QueryRowContext(ctx, `SELECT status FROM book_requests WHERE id=? AND dismissed=0`, id).Scan(&status); err != nil {
		return err
	}
	if status == StatusDownloading {
		return ErrDownloadActive
	}
	candidates, err := a.Candidates(ctx, id)
	if err != nil {
		return err
	}
	for _, c := range candidates {
		if c.Key == key {
			err = a.dispatch(ctx, id, "", c, true)
			if errors.Is(err, errTransferFailed) {
				if _, e := a.DB.ExecContext(ctx, `UPDATE book_requests SET status=?,updated_at=CURRENT_TIMESTAMP WHERE id=? AND status='downloading'`, status, id); e != nil {
					return e
				}
				if e := a.fail(ctx, key); e != nil {
					return e
				}
			}
			return err
		}
	}
	return ErrNotFound
}

func (a *Acquisition) process(ctx context.Context, id int64) error {
	var attempts int
	var searched *time.Time
	var status, requestFormat string
	var shouldSearch bool
	if err := a.DB.QueryRowContext(ctx, `SELECT attempts,searched_at,status,format,
		user_id!='catalog-monitor' OR (
			SELECT COUNT(*) FROM missing_monitored_formats f
			WHERE f.book_id=book_requests.book_id AND book_requests.format IN (f.format, 'both')
		) = CASE format WHEN 'both' THEN 2 ELSE 1 END
		FROM book_requests WHERE id=? AND dismissed=0`, id).Scan(&attempts, &searched, &status, &requestFormat, &shouldSearch); err != nil {
		return err
	}
	// Reconcile the current attempt by its queue link. Older completed downloads
	// can coexist with a manual upgrade, so candidate rank cannot identify it.
	var state, key string
	err := a.DB.QueryRowContext(ctx, `SELECT q.status, COALESCE(c.release_key,'')
		FROM download_queue q LEFT JOIN acquisition_candidates c ON c.queue_id=q.id
		WHERE q.request_id=? ORDER BY q.created_at DESC,q.rowid DESC LIMIT 1`, id).Scan(&state, &key)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	switch state {
	case "queued", "downloading", "dispatching", "importing", "converting", "staged":
		return nil
	case "completed":
		_, err = a.DB.ExecContext(ctx, `UPDATE book_requests SET status='available',
			completed_at=CURRENT_TIMESTAMP, book_id=COALESCE(book_id,(SELECT e.book_id FROM download_queue q
				JOIN book_editions e ON e.id=q.edition_id WHERE q.request_id=book_requests.id AND q.status='completed'
				ORDER BY q.created_at DESC,q.rowid DESC LIMIT 1)),updated_at=CURRENT_TIMESTAMP WHERE id=? AND dismissed=0`, id)
		if err != nil {
			return err
		}
		_, err = a.DB.ExecContext(ctx, `UPDATE books
			SET ebook_monitored=CASE WHEN r.format='m4b' AND books.audiobook_monitored IS NOT NULL THEN books.ebook_monitored ELSE 0 END,
			    audiobook_monitored=CASE WHEN r.format='epub' THEN COALESCE(books.audiobook_monitored, 0) ELSE 0 END,
			    updated_at=CURRENT_TIMESTAMP
			FROM book_requests r WHERE r.id=? AND books.id=r.book_id AND (books.ebook_monitored=1 OR books.audiobook_monitored=1)`, id)
		return err
	case "failed", "error":
		if key != "" {
			if err := a.fail(ctx, key); err != nil {
				return err
			}
		}
	}
	if !shouldSearch && (state == "failed" || state == "error") {
		_, err = a.DB.ExecContext(ctx, `UPDATE book_requests SET status='error',updated_at=CURRENT_TIMESTAMP
			WHERE id=? AND dismissed=0`, id)
		return err
	}
	if status == StatusAvailable || !shouldSearch {
		return nil
	}
	if attempts >= 3 {
		_, err = a.DB.ExecContext(ctx, `UPDATE book_requests SET status='error' WHERE id=? AND dismissed=0`, id)
		return err
	}
	if searched == nil || time.Since(*searched) >= 24*time.Hour {
		var backingOff bool
		if err := a.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM request_events
			WHERE request_id=? AND kind='search_error' AND occurred_at > datetime('now','-1 minute'))`, id).Scan(&backingOff); err != nil {
			return err
		}
		if backingOff {
			return nil
		}
		if err = a.refresh(ctx, id); err != nil {
			return err
		}
	}
	candidates, err := a.Candidates(ctx, id)
	if err != nil {
		return err
	}
	for _, c := range candidates {
		if attempts >= 3 {
			break
		}
		if c.Score <= 0 || c.Penalty < 0 || c.IsExcluded() {
			continue
		}
		attempts++
		if attempts > 1 {
			if err := a.logEvent(ctx, id, "retry", "evaluating", fmt.Sprintf("Trying release %d of 3", attempts)); err != nil {
				return err
			}
		}
		if err = a.dispatch(ctx, id, requestFormat, c, false); err == nil {
			return nil
		}
		if !errors.Is(err, errTransferFailed) {
			return err
		}
		if e := a.fail(ctx, c.Key); e != nil {
			return e
		}
	}
	status = StatusSearching
	if attempts >= 3 {
		status = StatusError
	}
	_, err = a.DB.ExecContext(ctx, `UPDATE book_requests SET status=?,updated_at=CURRENT_TIMESTAMP WHERE id=? AND dismissed=0 AND status != ?`, status, id, status)
	return err
}

func (a *Acquisition) Purge(ctx context.Context) error {
	_, err := a.DB.ExecContext(ctx, `DELETE FROM acquisition_candidates WHERE request_id IN (SELECT id FROM book_requests WHERE completed_at IS NOT NULL AND julianday(completed_at)<=julianday('now','-30 days'))`)
	return err
}

func (a *Acquisition) Tick(ctx context.Context) error {
	if err := a.Purge(ctx); err != nil {
		return err
	}
	rows, err := a.DB.QueryContext(ctx, `SELECT id FROM book_requests WHERE dismissed=0 AND status IN ('searching','downloading')`)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	var first error
	for _, id := range ids {
		if err := a.run(ctx, id, a.process); err != nil && !errors.Is(err, sql.ErrNoRows) && !errors.Is(err, context.Canceled) {
			slog.WarnContext(ctx, "book request processing failed", "request_id", id)
			if first == nil {
				first = err
			}
		}
	}
	return first
}
