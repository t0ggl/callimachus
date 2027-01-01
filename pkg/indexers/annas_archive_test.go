package indexers_test

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/t0ggl/callimachus/pkg/indexers"
	"github.com/t0ggl/callimachus/pkg/testutil"
)

func md5Hex(data []byte) string {
	sum := md5.Sum(data)
	return hex.EncodeToString(sum[:])
}

func TestAnnasArchive_SearchHTMLFixture(t *testing.T) {
	t.Parallel()

	htmlFixture := `
<html><body>
  <a href="/md5/0123456789abcdef0123456789abcdef" class="js-vim-focus">
    <h3>Red Rising</h3>
    <div class="text-xs">English [en], epub, 2.4 MB, Pierce Brown</div>
  </a>
  <a href="/md5/fedcba9876543210fedcba9876543210">
    <h3>Golden Son Audiobook</h3>
    <div class="text-xs">English [en], m4b, 350 MiB</div>
  </a>
</body></html>`

	mt := testutil.NewMockTransport()
	mt.RegisterResponse(
		"https://annas-archive.example/search?ext=epub&q=Red+Rising",
		http.StatusOK,
		[]byte(htmlFixture),
		nil,
	)

	client := indexers.NewAnnasArchiveClient("https://annas-archive.example", "", mt.Client())
	client.RateInterval = 0

	results, err := client.Search(context.Background(), "Red Rising", "epub")
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if results[0].MD5 != "0123456789abcdef0123456789abcdef" {
		t.Errorf("unexpected md5: %q", results[0].MD5)
	}
	if results[0].Title != "Red Rising" {
		t.Errorf("unexpected title: %q", results[0].Title)
	}
	if results[0].Format != "epub" {
		t.Errorf("unexpected format: %q", results[0].Format)
	}
	if results[0].SizeBytes != 2400000 {
		t.Errorf("expected size 2400000, got %d", results[0].SizeBytes)
	}
	if results[1].Format != "m4b" {
		t.Errorf("unexpected second format: %q", results[1].Format)
	}
	if results[1].SizeBytes != 350*1024*1024 {
		t.Errorf("expected size %d, got %d", 350*1024*1024, results[1].SizeBytes)
	}
}

func TestAnnasArchive_SearchJSONAndMD5Lookup(t *testing.T) {
	t.Parallel()

	hash := "abcdef0123456789abcdef0123456789"
	jsonFixture := `{"results":[{"md5":"` + hash + `","title":"Dune","author":"Frank Herbert","format":"epub","size_bytes":1800000,"publisher":"Chilton"}]}`

	mt := testutil.NewMockTransport()
	mt.RegisterResponse("https://annas-archive.example/search?q=Dune", http.StatusOK, []byte(jsonFixture), nil)
	mt.RegisterResponse("https://annas-archive.example/md5/"+hash, http.StatusOK, []byte(`{"md5":"`+hash+`","title":"Dune","format":"epub","size_bytes":1800000}`), nil)

	client := indexers.NewAnnasArchiveClient("https://annas-archive.example", "", mt.Client())
	client.RateInterval = 0

	list, err := client.Search(context.Background(), "Dune", "")
	if err != nil {
		t.Fatalf("JSON Search failed: %v", err)
	}
	if len(list) != 1 || list[0].Author != "Frank Herbert" || list[0].Publisher != "Chilton" {
		t.Fatalf("unexpected JSON search result: %+v", list)
	}

	byMD5, err := client.Search(context.Background(), strings.ToUpper(hash), "")
	if err != nil {
		t.Fatalf("MD5 lookup failed: %v", err)
	}
	if len(byMD5) != 1 || byMD5[0].MD5 != hash {
		t.Fatalf("unexpected MD5 lookup result: %+v", byMD5)
	}
}

func TestAnnasArchive_NormalizeISBN13AndExactEdition(t *testing.T) {
	t.Parallel()

	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"0-8044-2957-x", "9780804429573", true},
		{"9780804429573", "9780804429573", true},
		{"0345539788", "9780345539786", true},
		{"9780345539793", "9780345539793", true},
		{"9780345539786,9780345539793", "", false},
		{"invalid", "", false},
	}
	for _, tc := range cases {
		got, ok := indexers.NormalizeISBN13(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("NormalizeISBN13(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}

	// Single canonical ISBN matches even when provided as lowercase-x ISBN-10.
	single := indexers.AnnasArchiveRelease{
		Format: "epub",
		ISBNs:  []string{"0-8044-2957-x"},
	}
	if !indexers.MatchesExactEdition(single, "9780804429573", "epub") {
		t.Error("expected lowercase-x ISBN-10 to match canonical ISBN-13")
	}
	if indexers.MatchesExactEdition(single, "9780804429573", "pdf") {
		t.Error("expected format mismatch to fail exact edition check")
	}

	// Ambiguous record listing two distinct canonical ISBNs must be rejected.
	ambiguous := indexers.AnnasArchiveRelease{
		Format: "epub",
		ISBNs:  []string{"0345539788", "9780345539793"},
	}
	if indexers.MatchesExactEdition(ambiguous, "9780345539786", "epub") {
		t.Error("expected ambiguous multi-ISBN record to be rejected")
	}
}

func TestAnnasArchive_DownloadWithFastAPIAndMirrorFallback(t *testing.T) {
	t.Parallel()

	payload := []byte("PK\x03\x04valid-epub-payload")
	expectedMD5 := md5Hex(payload)
	corruptPayload := []byte("corrupted-bytes")

	mt := testutil.NewMockTransport()
	// Fast download API returns a mirror URL that serves 503.
	mt.RegisterResponse(
		"https://annas-archive.example/dyn/api/fast_download.json?md5="+expectedMD5+"&key=secret-key",
		http.StatusOK,
		[]byte(`{"download_url":"https://mirror-bad.example/file.epub"}`),
		nil,
	)
	mt.RegisterResponse("https://mirror-bad.example/file.epub", http.StatusServiceUnavailable, []byte("busy"), nil)
	// Second mirror serves corrupt bytes (must fail MD5 check).
	mt.RegisterResponse("https://mirror-corrupt.example/file.epub", http.StatusOK, corruptPayload, nil)
	// Third mirror serves valid bytes matching MD5.
	mt.RegisterResponse("https://mirror-good.example/file.epub", http.StatusOK, payload, nil)
	// Detail lookup fails (mirrors already present on release).
	mt.RegisterResponse("https://annas-archive.example/md5/"+expectedMD5, http.StatusNotFound, []byte("nope"), nil)

	client := indexers.NewAnnasArchiveClient("https://annas-archive.example", "secret-key", mt.Client())
	client.RateInterval = 0

	destDir := t.TempDir()
	rel := indexers.AnnasArchiveRelease{
		MD5:     expectedMD5,
		Title:   "Red Rising",
		Author:  "Pierce Brown",
		Format:  "epub",
		Mirrors: []string{"https://mirror-corrupt.example/file.epub", "https://mirror-good.example/file.epub"},
	}

	gotPath, err := client.Download(context.Background(), rel, destDir)
	if err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	if filepath.Dir(gotPath) != destDir {
		t.Errorf("expected file in %s, got %s", destDir, gotPath)
	}
	gotBytes, err := os.ReadFile(gotPath)
	if err != nil {
		t.Fatalf("read downloaded file: %v", err)
	}
	if string(gotBytes) != string(payload) {
		t.Errorf("downloaded content mismatch")
	}

	// Ensure no stray temp files remain.
	entries, err := os.ReadDir(destDir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	if len(entries) != 1 {
		t.Errorf("expected exactly 1 staged file, got %d", len(entries))
	}
}

func TestAnnasArchive_ProviderSearchAndGrab(t *testing.T) {
	t.Parallel()

	payload := []byte("epub-provider-bytes")
	hash := md5Hex(payload)
	searchResp, _ := json.Marshal([]indexers.AnnasArchiveRelease{
		{
			MD5:         hash,
			Title:       "The Hobbit",
			Author:      "J.R.R. Tolkien",
			Format:      "epub",
			SizeBytes:   123456,
			DownloadURL: "https://cdn.example/hobbit.epub",
		},
	})

	mt := testutil.NewMockTransport()
	mt.RegisterResponse("https://annas-archive.example/search?ext=epub&q=The+Hobbit", http.StatusOK, searchResp, nil)
	mt.RegisterResponse("https://annas-archive.example/md5/"+hash, http.StatusNotFound, nil, nil)
	mt.RegisterResponse("https://cdn.example/hobbit.epub", http.StatusOK, payload, nil)

	client := indexers.NewAnnasArchiveClient("https://annas-archive.example", "", mt.Client())
	client.RateInterval = 0
	stagingDir := t.TempDir()

	provider := indexers.NewAnnasArchiveProvider(client, stagingDir)
	if provider.Name() != "annas_archive" {
		t.Errorf("unexpected provider name: %q", provider.Name())
	}

	releases, err := provider.Search(context.Background(), indexers.SearchRequest{Query: "The Hobbit", Format: "epub"})
	if err != nil {
		t.Fatalf("Provider.Search failed: %v", err)
	}
	if len(releases) != 1 {
		t.Fatalf("expected 1 release, got %d", len(releases))
	}
	if !releases[0].Valid() {
		t.Fatalf("expected valid release, got %+v", releases[0])
	}
	if releases[0].Source != "Anna's Archive" {
		t.Errorf("expected source %q, got %q", "Anna's Archive", releases[0].Source)
	}
	if err := provider.Grab(context.Background(), releases[0]); err != nil {
		t.Fatalf("Provider.Grab failed: %v", err)
	}

	entries, err := os.ReadDir(stagingDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 file in staging dir, got %v (err=%v)", entries, err)
	}
}
