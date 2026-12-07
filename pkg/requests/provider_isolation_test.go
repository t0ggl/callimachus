package requests_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/t0ggl/callimachus/pkg/testutil"
)

// TestProviderIsolation enforces that core acquisition and post-download packages
// remain completely agnostic to specific indexer or downloader implementations.
// Provider-specific logic must live inside that provider's own file under pkg/indexers/.
func TestProviderIsolation(t *testing.T) {
	root := testutil.RepoRoot()
	protectedDirs := []string{
		filepath.Join(root, "pkg", "requests"),
		filepath.Join(root, "pkg", "downloaders"),
	}
	forbiddenTokens := []string{
		"prowlarr",
		"jackett",
		"qbittorrent",
		"sabnzbd",
		"transmission",
		"deluge",
		"nzbget",
	}

	for _, dir := range protectedDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read %s: %v", dir, err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			fullPath := filepath.Join(dir, name)
			data, err := os.ReadFile(fullPath)
			if err != nil {
				t.Fatalf("read %s: %v", fullPath, err)
			}
			lower := strings.ToLower(string(data))
			for _, token := range forbiddenTokens {
				if strings.Contains(lower, token) {
					rel, _ := filepath.Rel(root, fullPath)
					t.Errorf("%s contains provider-specific reference %q; keep provider logic isolated inside pkg/indexers/", rel, token)
				}
			}
		}
	}
}
