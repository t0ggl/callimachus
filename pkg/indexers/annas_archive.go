package indexers

import (
	"context"
	"crypto/md5" //nolint:gosec // Anna's Archive identifies files by MD5 checksum.
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultAnnasArchiveBaseURL is the default Anna's Archive mirror URL.
	DefaultAnnasArchiveBaseURL = "https://annas-archive.org"

	annasArchiveProviderName = "annas_archive"
	defaultAnnasRateInterval = 1 * time.Second
	maxAnnasDownloadSize     = 2 << 30 // 2 GiB safety cap
)

var (
	annasMD5Pattern        = regexp.MustCompile(`(?i)^[0-9a-f]{32}$`)
	annasMD5PathPattern    = regexp.MustCompile(`(?i)/md5/([0-9a-f]{32})`)
	annasAnchorPattern     = regexp.MustCompile(`(?is)<a\b[^>]*href=["']([^"']*?/md5/[0-9a-f]{32}[^"']*)["'][^>]*>(.*?)</a>`)
	annasHeadingPattern    = regexp.MustCompile(`(?is)<h3[^>]*>(.*?)</h3>`)
	annasTagPattern        = regexp.MustCompile(`(?is)<[^>]+>`)
	annasMetaSizePattern   = regexp.MustCompile(`(?i)\b(\d+(?:\.\d+)?)\s*(B|KB|MB|GB|KiB|MiB|GiB)\b`)
	annasFormatPattern     = regexp.MustCompile(`(?i)\b(epub|pdf|mobi|azw3|azw|cbr|cbz|fb2|djvu|m4b|mp3|zip|rar)\b`)
	annasSlowLinkPattern   = regexp.MustCompile(`(?is)<a\b[^>]*href=["']([^"']*?/slow_download/[^"']+)["'][^>]*>`)
	annasDirectLinkPattern = regexp.MustCompile(`(?is)<a\b[^>]*class=["'][^"']*js-download-link[^"']*["'][^>]*href=["']([^"']+)["'][^>]*>`)
	annasISBNFieldPattern  = regexp.MustCompile(`(?is)(?:data-isbn|isbn(?:10|13)?["']?\s*[:=]\s*["']?)([0-9Xx\-\s,]+)`)
	annasWhitespacePattern = regexp.MustCompile(`\s+`)
)

// AnnasArchiveRelease represents a candidate release extracted from Anna's Archive.
type AnnasArchiveRelease struct {
	MD5         string   `json:"md5"`
	Title       string   `json:"title"`
	Author      string   `json:"author,omitempty"`
	Format      string   `json:"format,omitempty"`
	SizeBytes   int64    `json:"size_bytes,omitempty"`
	Publisher   string   `json:"publisher,omitempty"`
	Language    string   `json:"language,omitempty"`
	ISBNs       []string `json:"isbns,omitempty"`
	Mirrors     []string `json:"mirrors,omitempty"`
	DetailURL   string   `json:"detail_url,omitempty"`
	DownloadURL string   `json:"download_url,omitempty"`
}

// AnnasArchiveFastDownloadResponse represents the JSON response from the fast-download API endpoint.
type AnnasArchiveFastDownloadResponse struct {
	DownloadURL string `json:"download_url"`
	Error       string `json:"error,omitempty"`
}

// AnnasArchiveClient communicates with Anna's Archive search, detail, and download endpoints.
type AnnasArchiveClient struct {
	BaseURL      string
	MirrorURLs   []string
	APIKey       string
	HTTPClient   *http.Client
	RateInterval time.Duration
	UserAgent    string

	rateMu      sync.Mutex
	lastRequest time.Time
}

// NewAnnasArchiveClient creates a new AnnasArchiveClient with safe defaults.
func NewAnnasArchiveClient(baseURL, apiKey string, httpClient *http.Client) *AnnasArchiveClient {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = DefaultAnnasArchiveBaseURL
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &AnnasArchiveClient{
		BaseURL:      base,
		APIKey:       strings.TrimSpace(apiKey),
		HTTPClient:   httpClient,
		RateInterval: defaultAnnasRateInterval,
		UserAgent:    "Callimachus/1.0",
	}
}

func (c *AnnasArchiveClient) mirrors() []string {
	seen := map[string]bool{}
	var out []string
	add := func(raw string) {
		trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
		if trimmed != "" && !seen[trimmed] {
			seen[trimmed] = true
			out = append(out, trimmed)
		}
	}
	add(c.BaseURL)
	for _, m := range c.MirrorURLs {
		add(m)
	}
	if len(out) == 0 {
		add(DefaultAnnasArchiveBaseURL)
	}
	return out
}

func (c *AnnasArchiveClient) waitRateLimit(ctx context.Context) error {
	if c.RateInterval <= 0 {
		return nil
	}
	c.rateMu.Lock()
	defer c.rateMu.Unlock()

	if !c.lastRequest.IsZero() {
		wait := c.RateInterval - time.Since(c.lastRequest)
		if wait > 0 {
			timer := time.NewTimer(wait)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
			}
		}
	}
	c.lastRequest = time.Now()
	return nil
}

func (c *AnnasArchiveClient) doGet(ctx context.Context, targetURL string) (*http.Response, error) {
	if err := c.waitRateLimit(ctx); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}
	req.Header.Set("Accept", "text/html,application/json;q=0.9,*/*;q=0.8")
	return c.HTTPClient.Do(req)
}

// Search queries Anna's Archive by title/author, ISBN, or MD5 hash.
// If an MD5 hash is supplied directly, it fetches that item's detail record.
func (c *AnnasArchiveClient) Search(ctx context.Context, query, format string) ([]AnnasArchiveRelease, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, nil
	}
	if annasMD5Pattern.MatchString(q) {
		rel, err := c.GetDetail(ctx, strings.ToLower(q))
		if err != nil {
			return nil, err
		}
		return []AnnasArchiveRelease{rel}, nil
	}

	var lastErr error
	for _, base := range c.mirrors() {
		searchURL := buildAnnasSearchURL(base, q, format)
		resp, err := c.doGet(ctx, searchURL)
		if err != nil {
			lastErr = fmt.Errorf("annas archive search (%s): %w", base, err)
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = fmt.Errorf("annas archive search read (%s): %w", base, readErr)
			continue
		}
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("annas archive search (%s): HTTP %d", base, resp.StatusCode)
			continue
		}

		results, err := parseAnnasSearchBody(body, base)
		if err != nil {
			lastErr = fmt.Errorf("annas archive parse (%s): %w", base, err)
			continue
		}
		return results, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, nil
}

// GetDetail fetches a single record's detail page by MD5 across configured mirrors.
func (c *AnnasArchiveClient) GetDetail(ctx context.Context, md5Hash string) (AnnasArchiveRelease, error) {
	hash := strings.ToLower(strings.TrimSpace(md5Hash))
	if !annasMD5Pattern.MatchString(hash) {
		return AnnasArchiveRelease{}, fmt.Errorf("annas archive: invalid md5 hash %q", md5Hash)
	}
	var lastErr error
	for _, base := range c.mirrors() {
		detailURL := base + "/md5/" + hash
		resp, err := c.doGet(ctx, detailURL)
		if err != nil {
			lastErr = fmt.Errorf("annas archive detail (%s): %w", base, err)
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = fmt.Errorf("annas archive detail read (%s): %w", base, readErr)
			continue
		}
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("annas archive detail (%s): HTTP %d", base, resp.StatusCode)
			continue
		}
		rel := parseAnnasDetailBody(body, hash, base, detailURL)
		return rel, nil
	}
	return AnnasArchiveRelease{}, lastErr
}

// ResolveDownloadURL resolves direct download mirror URLs for an MD5 hash.
// When an API key is configured, the fast-download JSON API is attempted first,
// falling back to detail-page mirrors if needed.
func (c *AnnasArchiveClient) ResolveDownloadURL(ctx context.Context, rel AnnasArchiveRelease) ([]string, error) {
	hash := strings.ToLower(strings.TrimSpace(rel.MD5))
	var candidates []string
	seen := map[string]bool{}
	add := func(u string) {
		u = strings.TrimSpace(u)
		if u != "" && !seen[u] {
			seen[u] = true
			candidates = append(candidates, u)
		}
	}

	if rel.DownloadURL != "" {
		add(rel.DownloadURL)
	}

	if c.APIKey != "" && annasMD5Pattern.MatchString(hash) {
		for _, base := range c.mirrors() {
			fastURL := fmt.Sprintf("%s/dyn/api/fast_download.json?md5=%s&key=%s", base, url.QueryEscape(hash), url.QueryEscape(c.APIKey))
			resp, err := c.doGet(ctx, fastURL)
			if err != nil {
				slog.WarnContext(ctx, "annas archive fast download request failed", "mirror", base)
				continue
			}
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			_ = resp.Body.Close()
			if readErr != nil || resp.StatusCode != http.StatusOK {
				continue
			}
			var fastResp AnnasArchiveFastDownloadResponse
			if err := json.Unmarshal(body, &fastResp); err == nil && strings.TrimSpace(fastResp.DownloadURL) != "" {
				add(fastResp.DownloadURL)
				break
			}
		}
	}

	for _, m := range rel.Mirrors {
		add(m)
	}

	if annasMD5Pattern.MatchString(hash) {
		if detail, err := c.GetDetail(ctx, hash); err == nil {
			if detail.DownloadURL != "" {
				add(detail.DownloadURL)
			}
			for _, m := range detail.Mirrors {
				add(m)
			}
		}
	}

	if len(candidates) == 0 {
		return nil, fmt.Errorf("annas archive: no download mirrors available for %s", hash)
	}
	return candidates, nil
}

// Download fetches the release into destDir atomically, trying mirror fallbacks.
// If rel.MD5 is a valid 32-hex MD5 hash, downloaded bytes are verified against it.
// Returns the final destination file path.
func (c *AnnasArchiveClient) Download(ctx context.Context, rel AnnasArchiveRelease, destDir string) (string, error) {
	if strings.TrimSpace(destDir) == "" {
		return "", errors.New("annas archive: staging directory is not configured")
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", fmt.Errorf("annas archive: create staging dir: %w", err)
	}

	mirrors, err := c.ResolveDownloadURL(ctx, rel)
	if err != nil {
		return "", err
	}

	expectedMD5 := strings.ToLower(strings.TrimSpace(rel.MD5))
	verifyMD5 := annasMD5Pattern.MatchString(expectedMD5)

	filename := buildStagedFilename(rel)
	finalPath := filepath.Join(destDir, filename)

	var lastErr error
	for _, mirrorURL := range mirrors {
		resolvedURL := mirrorURL
		// If a mirror points to a /slow_download/ HTML page, try extracting the direct link.
		if strings.Contains(resolvedURL, "/slow_download/") {
			if direct, err := c.extractDirectLink(ctx, resolvedURL); err == nil && direct != "" {
				resolvedURL = direct
			}
		}

		err := c.downloadSingleMirror(ctx, resolvedURL, finalPath, expectedMD5, verifyMD5)
		if err == nil {
			return finalPath, nil
		}
		lastErr = err
		slog.WarnContext(ctx, "annas archive mirror download failed, trying next mirror", "error", err)
	}
	return "", fmt.Errorf("annas archive: all mirrors failed: %w", lastErr)
}

func (c *AnnasArchiveClient) extractDirectLink(ctx context.Context, pageURL string) (string, error) {
	resp, err := c.doGet(ctx, pageURL)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", err
	}
	if m := annasDirectLinkPattern.FindSubmatch(body); len(m) > 1 {
		return resolveURL(pageURL, string(m[1])), nil
	}
	return "", errors.New("no direct download link found")
}

func (c *AnnasArchiveClient) downloadSingleMirror(ctx context.Context, mirrorURL, finalPath, expectedMD5 string, verifyMD5 bool) error {
	resp, err := c.doGet(ctx, mirrorURL)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	destDir := filepath.Dir(finalPath)
	// Use a dotfile prefix so StagingMonitor ignores the in-progress file until atomic rename.
	tmpFile, err := os.CreateTemp(destDir, ".annas-archive-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanup := func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
	}

	// nosemgrep: go.lang.security.audit.crypto.use_of_weak_crypto.use-of-md5 -- Anna's Archive identifies and verifies downloads by MD5 checksum.
	hasher := md5.New() //nolint:gosec // Anna's Archive verifies file integrity by MD5.
	writer := io.MultiWriter(tmpFile, hasher)
	written, err := io.Copy(writer, io.LimitReader(resp.Body, maxAnnasDownloadSize+1))
	if err != nil {
		cleanup()
		return fmt.Errorf("stream download: %w", err)
	}
	if written == 0 {
		cleanup()
		return errors.New("empty response body")
	}
	if written > maxAnnasDownloadSize {
		cleanup()
		return fmt.Errorf("file exceeds safety limit of %d bytes", maxAnnasDownloadSize)
	}
	if verifyMD5 {
		actual := hex.EncodeToString(hasher.Sum(nil))
		if actual != expectedMD5 {
			cleanup()
			return fmt.Errorf("md5 mismatch: expected %s, got %s", expectedMD5, actual)
		}
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("finalize staged file: %w", err)
	}
	return nil
}

// AnnasArchiveProvider implements Provider backed by AnnasArchiveClient.
type AnnasArchiveProvider struct {
	client     *AnnasArchiveClient
	stagingDir string
}

// NewAnnasArchiveProvider wraps an AnnasArchiveClient as an acquisition Provider.
func NewAnnasArchiveProvider(client *AnnasArchiveClient, stagingDir string) *AnnasArchiveProvider {
	return &AnnasArchiveProvider{
		client:     client,
		stagingDir: strings.TrimSpace(stagingDir),
	}
}

func (p *AnnasArchiveProvider) Name() string { return annasArchiveProviderName }

func (p *AnnasArchiveProvider) Search(ctx context.Context, req SearchRequest) ([]Release, error) {
	if p == nil || p.client == nil {
		return nil, ErrProviderNotConfigured
	}
	items, err := p.client.Search(ctx, req.Query, req.Format)
	if err != nil {
		return nil, err
	}
	out := make([]Release, 0, len(items))
	for _, item := range items {
		if strings.TrimSpace(item.MD5) == "" || strings.TrimSpace(item.Title) == "" {
			continue
		}
		raw, _ := json.Marshal(item)
		displayTitle := formatReleaseDisplayTitle(item)
		out = append(out, Release{
			Provider:   p.Name(),
			Source:     "Anna's Archive",
			ID:         strings.ToLower(item.MD5),
			TaskID:     strings.ToLower(item.MD5),
			Title:      displayTitle,
			Protocol:   "http",
			Size:       item.SizeBytes,
			Verified:   true,
			Categories: categoriesForFormat(item.Format),
			Raw:        raw,
		})
	}
	return out, nil
}

func (p *AnnasArchiveProvider) Grab(ctx context.Context, release Release) error {
	if p == nil || p.client == nil {
		return ErrProviderNotConfigured
	}
	if p.stagingDir == "" {
		return errors.New("annas archive grab: completed download root is not configured")
	}
	var item AnnasArchiveRelease
	if len(release.Raw) > 0 {
		if err := json.Unmarshal(release.Raw, &item); err != nil {
			return fmt.Errorf("annas archive grab: invalid release payload: %w", err)
		}
	}
	if item.MD5 == "" {
		item.MD5 = strings.TrimSpace(release.ID)
	}
	if item.Title == "" {
		item.Title = strings.TrimSpace(release.Title)
	}
	_, err := p.client.Download(ctx, item, p.stagingDir)
	return err
}

func buildAnnasSearchURL(base, query, format string) string {
	vals := url.Values{"q": {query}}
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "epub":
		vals.Set("ext", "epub")
	case "pdf":
		vals.Set("ext", "pdf")
	case "m4b":
		vals.Set("ext", "m4b")
	}
	return base + "/search?" + vals.Encode()
}

func parseAnnasSearchBody(body []byte, baseURL string) ([]AnnasArchiveRelease, error) {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return nil, nil
	}
	// Support JSON fixture / API responses in addition to HTML search pages.
	if strings.HasPrefix(trimmed, "[") || strings.HasPrefix(trimmed, "{") {
		var list []AnnasArchiveRelease
		if err := json.Unmarshal(body, &list); err == nil {
			return normalizeAnnasReleases(list, baseURL), nil
		}
		var wrapped struct {
			Results []AnnasArchiveRelease `json:"results"`
			Items   []AnnasArchiveRelease `json:"items"`
		}
		if err := json.Unmarshal(body, &wrapped); err == nil {
			if len(wrapped.Results) > 0 {
				return normalizeAnnasReleases(wrapped.Results, baseURL), nil
			}
			return normalizeAnnasReleases(wrapped.Items, baseURL), nil
		}
	}

	return parseAnnasSearchHTML(trimmed, baseURL), nil
}

func normalizeAnnasReleases(items []AnnasArchiveRelease, baseURL string) []AnnasArchiveRelease {
	out := make([]AnnasArchiveRelease, 0, len(items))
	for _, it := range items {
		it.MD5 = strings.ToLower(strings.TrimSpace(it.MD5))
		it.Format = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(it.Format), "."))
		it.Title = strings.TrimSpace(it.Title)
		it.Author = strings.TrimSpace(it.Author)
		if it.DetailURL == "" && annasMD5Pattern.MatchString(it.MD5) {
			it.DetailURL = baseURL + "/md5/" + it.MD5
		}
		if it.MD5 != "" && it.Title != "" {
			out = append(out, it)
		}
	}
	return out
}

func parseAnnasSearchHTML(htmlBody, baseURL string) []AnnasArchiveRelease {
	matches := annasAnchorPattern.FindAllStringSubmatch(htmlBody, -1)
	seen := map[string]bool{}
	var results []AnnasArchiveRelease

	for _, m := range matches {
		if len(m) < 3 {
			continue
		}
		href := m[1]
		inner := m[2]
		md5Match := annasMD5PathPattern.FindStringSubmatch(href)
		if len(md5Match) < 2 {
			continue
		}
		hash := strings.ToLower(md5Match[1])
		if seen[hash] {
			continue
		}
		seen[hash] = true

		title := ""
		if hm := annasHeadingPattern.FindStringSubmatch(inner); len(hm) > 1 {
			title = cleanHTMLText(hm[1])
		}
		plain := cleanHTMLText(inner)
		if title == "" {
			title = plain
		}
		if title == "" {
			continue
		}

		format := ""
		if fm := annasFormatPattern.FindStringSubmatch(plain); len(fm) > 1 {
			format = strings.ToLower(fm[1])
		}
		var sizeBytes int64
		if sm := annasMetaSizePattern.FindStringSubmatch(plain); len(sm) >= 3 {
			sizeBytes = parseHumanSize(sm[1], sm[2])
		}

		results = append(results, AnnasArchiveRelease{
			MD5:       hash,
			Title:     title,
			Format:    format,
			SizeBytes: sizeBytes,
			DetailURL: resolveURL(baseURL, href),
		})
	}
	return results
}

func parseAnnasDetailBody(body []byte, md5Hash, baseURL, detailURL string) AnnasArchiveRelease {
	trimmed := strings.TrimSpace(string(body))
	if strings.HasPrefix(trimmed, "{") {
		var rel AnnasArchiveRelease
		if err := json.Unmarshal(body, &rel); err == nil {
			if rel.MD5 == "" {
				rel.MD5 = md5Hash
			}
			rel.MD5 = strings.ToLower(rel.MD5)
			rel.Format = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(rel.Format), "."))
			if rel.DetailURL == "" {
				rel.DetailURL = detailURL
			}
			return rel
		}
	}

	rel := AnnasArchiveRelease{
		MD5:       md5Hash,
		DetailURL: detailURL,
	}
	if hm := annasHeadingPattern.FindStringSubmatch(trimmed); len(hm) > 1 {
		rel.Title = cleanHTMLText(hm[1])
	}
	plain := cleanHTMLText(trimmed)
	if fm := annasFormatPattern.FindStringSubmatch(plain); len(fm) > 1 {
		rel.Format = strings.ToLower(fm[1])
	}
	if sm := annasMetaSizePattern.FindStringSubmatch(plain); len(sm) >= 3 {
		rel.SizeBytes = parseHumanSize(sm[1], sm[2])
	}

	// Extract direct download links and slow download mirrors.
	seen := map[string]bool{}
	addMirror := func(raw string) {
		resolved := resolveURL(baseURL, raw)
		if resolved != "" && !seen[resolved] {
			seen[resolved] = true
			rel.Mirrors = append(rel.Mirrors, resolved)
		}
	}
	for _, m := range annasDirectLinkPattern.FindAllStringSubmatch(trimmed, -1) {
		if len(m) > 1 {
			if rel.DownloadURL == "" {
				rel.DownloadURL = resolveURL(baseURL, m[1])
			}
			addMirror(m[1])
		}
	}
	for _, m := range annasSlowLinkPattern.FindAllStringSubmatch(trimmed, -1) {
		if len(m) > 1 {
			addMirror(m[1])
		}
	}

	// Extract ISBNs from detail page (skipping comma-separated multi-ISBN blobs in a single field).
	for _, m := range annasISBNFieldPattern.FindAllStringSubmatch(trimmed, -1) {
		if len(m) < 2 {
			continue
		}
		rawISBN := strings.TrimSpace(m[1])
		if strings.Contains(rawISBN, ",") {
			continue
		}
		if canonical, ok := NormalizeISBN13(rawISBN); ok {
			rel.ISBNs = appendUnique(rel.ISBNs, canonical)
		}
	}

	return rel
}

// NormalizeISBN13 normalizes a valid ISBN-10 (including lowercase 'x' check digit) or ISBN-13
// to its canonical 13-digit ISBN-13 form.
func NormalizeISBN13(raw string) (string, bool) {
	cleaned := strings.NewReplacer("-", "", " ", "", "\t", "").Replace(strings.TrimSpace(raw))
	if strings.Contains(cleaned, ",") {
		return "", false
	}
	switch len(cleaned) {
	case 10:
		sum := 0
		for i := 0; i < 9; i++ {
			ch := cleaned[i]
			if ch < '0' || ch > '9' {
				return "", false
			}
			sum += int(ch-'0') * (10 - i)
		}
		last := cleaned[9]
		switch {
		case last >= '0' && last <= '9':
			sum += int(last - '0')
		case last == 'x' || last == 'X':
			sum += 10
		default:
			return "", false
		}
		if sum%11 != 0 {
			return "", false
		}
		prefix := "978" + cleaned[:9]
		return prefix + strconv.Itoa(isbn13CheckDigit(prefix)), true
	case 13:
		for i := 0; i < 13; i++ {
			if cleaned[i] < '0' || cleaned[i] > '9' {
				return "", false
			}
		}
		if !strings.HasPrefix(cleaned, "978") && !strings.HasPrefix(cleaned, "979") {
			return "", false
		}
		if isbn13CheckDigit(cleaned[:12]) != int(cleaned[12]-'0') {
			return "", false
		}
		return cleaned, true
	default:
		return "", false
	}
}

func isbn13CheckDigit(first12 string) int {
	sum := 0
	for i := 0; i < 12; i++ {
		d := int(first12[i] - '0')
		if i%2 == 0 {
			sum += d
		} else {
			sum += d * 3
		}
	}
	return (10 - (sum % 10)) % 10
}

// MatchesExactEdition reports whether rel's ISBN metadata unambiguously matches requestedISBN
// (exactly one canonical ISBN-13 present, equal to the normalized requested ISBN) and matches
// requestedFormat when non-empty.
func MatchesExactEdition(rel AnnasArchiveRelease, requestedISBN, requestedFormat string) bool {
	targetISBN, ok := NormalizeISBN13(requestedISBN)
	if !ok {
		return false
	}
	if reqFmt := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(requestedFormat), ".")); reqFmt != "" {
		relFmt := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(rel.Format), "."))
		if relFmt != reqFmt {
			return false
		}
	}
	canonicalSet := make([]string, 0, len(rel.ISBNs))
	for _, raw := range rel.ISBNs {
		if norm, valid := NormalizeISBN13(raw); valid {
			canonicalSet = appendUnique(canonicalSet, norm)
		}
	}
	return len(canonicalSet) == 1 && canonicalSet[0] == targetISBN
}

func formatReleaseDisplayTitle(rel AnnasArchiveRelease) string {
	title := strings.TrimSpace(rel.Title)
	if rel.Author != "" && !strings.Contains(strings.ToLower(title), strings.ToLower(rel.Author)) {
		title = fmt.Sprintf("%s - %s", title, rel.Author)
	}
	if rel.Format != "" && !strings.Contains(strings.ToLower(title), "."+strings.ToLower(rel.Format)) && !strings.Contains(strings.ToLower(title), " "+strings.ToLower(rel.Format)) {
		title = fmt.Sprintf("%s [%s]", title, strings.ToUpper(rel.Format))
	}
	return title
}

func buildStagedFilename(rel AnnasArchiveRelease) string {
	base := formatReleaseDisplayTitle(rel)
	if base == "" {
		base = rel.MD5
	}
	// Replace filesystem-unsafe characters.
	replacer := strings.NewReplacer("/", "_", "\\", "_", ":", " -", "*", "", "?", "", "\"", "", "<", "", ">", "", "|", "")
	base = strings.TrimSpace(replacer.Replace(base))
	if base == "" {
		base = "download"
	}
	ext := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(rel.Format), "."))
	if ext == "" {
		ext = "epub"
	}
	return base + "." + ext
}

func categoriesForFormat(format string) []int {
	switch strings.ToLower(strings.TrimPrefix(strings.TrimSpace(format), ".")) {
	case "m4b", "mp3":
		return []int{CategoryAudioAudiobook}
	default:
		return []int{CategoryBooks, CategoryBooksEBook}
	}
}

func parseHumanSize(numStr, unit string) int64 {
	val, err := strconv.ParseFloat(numStr, 64)
	if err != nil || val < 0 {
		return 0
	}
	switch strings.ToUpper(unit) {
	case "B":
		return int64(val)
	case "KB":
		return int64(val * 1000)
	case "KIB":
		return int64(val * 1024)
	case "MB":
		return int64(val * 1000 * 1000)
	case "MIB":
		return int64(val * 1024 * 1024)
	case "GB":
		return int64(val * 1000 * 1000 * 1000)
	case "GIB":
		return int64(val * 1024 * 1024 * 1024)
	default:
		return 0
	}
}

func resolveURL(base, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	if strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") {
		return ref
	}
	baseURL, err := url.Parse(base)
	if err != nil {
		return ref
	}
	refURL, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	return baseURL.ResolveReference(refURL).String()
}

func cleanHTMLText(raw string) string {
	stripped := annasTagPattern.ReplaceAllString(raw, " ")
	stripped = strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", "\"", "&#39;", "'", "&nbsp;", " ").Replace(stripped)
	return strings.TrimSpace(annasWhitespacePattern.ReplaceAllString(stripped, " "))
}

func appendUnique(slice []string, val string) []string {
	for _, existing := range slice {
		if existing == val {
			return slice
		}
	}
	return append(slice, val)
}
