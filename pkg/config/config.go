package config

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/t0ggl/callimachus/pkg/database"
	"github.com/t0ggl/callimachus/pkg/downloaders"
)

// Standardized setting keys in lowercase_snake_case.
// Every setting's environment variable is automatically derived via
// EnvVarName(key) -> "CALLIMACHUS_" + strings.ToUpper(key).
const (
	KeyGoogleBooksAPIKey      = "google_books_api_key"
	KeyHardcoverAPIKey        = "hardcover_api_key"
	KeyOpenLibraryEnabled     = "openlibrary_enabled"
	KeyCompletedDownloadRoot  = "completed_download_root"
	KeyLogLevel               = "log_level"
	KeyLibraryRoot            = "library_root"
	KeyProwlarrURL            = "prowlarr_url"
	KeyProwlarrAPIKey         = "prowlarr_api_key"
	KeyProwlarrSyncInterval   = "prowlarr_sync_interval"
	KeyAnnasArchiveEnabled    = "annas_archive_enabled"
	KeyAnnasArchiveBaseURL    = "annas_archive_base_url"
	KeyAnnasArchiveAPIKey     = "annas_archive_api_key"
	KeyIntakeRoot             = "intake_root"
	KeyIntakePollInterval     = "intake_poll_interval"
	KeyStagingPollInterval    = "staging_poll_interval"
	KeyQualityProfileName     = "quality_profile_name"
	KeyAllowedLanguages       = "allowed_languages"
	KeyAllowedFormats         = "allowed_formats"
	KeyPreferSingleFileM4B    = "prefer_single_file_m4b"
	KeyMaxAudiobookSizeMB     = "max_audiobook_size_mb"
	KeyMaxEbookSizeMB         = "max_ebook_size_mb"
	KeyConvertEbooks          = "convert_ebooks"
	KeyEbookTargetFormat      = "ebook_target_format"
	KeyEbookFormatPreferences = "ebook_format_preferences"
	KeyBundleSeriesInLibrary  = "bundle_series_in_library"
	KeyDefaultSearchFormat    = "default_search_format"
)

// DefaultSearchFormat is the format selected when no preference is configured.
const DefaultSearchFormat = "ebook"

// Bootstrap setting keys (resolved before opening SQLite).
const (
	BootstrapKeyConfigDir      = "config_dir"
	BootstrapKeyDatabasePath   = "database_path"
	BootstrapKeyHost           = "host"
	BootstrapKeyPort           = "port"
	BootstrapKeyEmbeddedWorker = "embedded_worker"
)

// SettingKind classifies how a setting value is parsed and formatted.
type SettingKind string

const (
	KindString     SettingKind = "string"
	KindInt        SettingKind = "int"
	KindBool       SettingKind = "bool"
	KindStringList SettingKind = "string_list"
	KindDuration   SettingKind = "duration"
)

// SettingSpec declares a single configuration setting in the central registry.
type SettingSpec struct {
	Key     string
	Kind    SettingKind
	Secret  bool
	Default string
}

// EnvVarName derives the standardized environment variable name for any setting key.
// For example, "library_root" -> "CALLIMACHUS_LIBRARY_ROOT".
func EnvVarName(settingKey string) string {
	normalized := strings.NewReplacer(".", "_", "-", "_").Replace(strings.TrimSpace(settingKey))
	return "CALLIMACHUS_" + strings.ToUpper(normalized)
}

var registry = []SettingSpec{
	{Key: KeyConvertEbooks, Kind: KindBool, Default: "false"},
	{Key: KeyBundleSeriesInLibrary, Kind: KindBool, Default: "true"},
	{Key: KeyDefaultSearchFormat, Kind: KindString, Default: DefaultSearchFormat},
	{Key: KeyEbookTargetFormat, Kind: KindString, Default: "EPUB"},
	{Key: KeyGoogleBooksAPIKey, Kind: KindString, Secret: true},
	{Key: KeyHardcoverAPIKey, Kind: KindString, Secret: true},
	{Key: KeyOpenLibraryEnabled, Kind: KindBool, Default: "true"},
	{Key: KeyLibraryRoot, Kind: KindString},
	{Key: KeyLogLevel, Kind: KindString, Default: "info"},
	{Key: KeyCompletedDownloadRoot, Kind: KindString},
	{Key: KeyProwlarrURL, Kind: KindString},
	{Key: KeyProwlarrAPIKey, Kind: KindString, Secret: true},
	{Key: KeyProwlarrSyncInterval, Kind: KindDuration, Default: "1h"},
	{Key: KeyAnnasArchiveEnabled, Kind: KindBool, Default: "false"},
	{Key: KeyAnnasArchiveBaseURL, Kind: KindString, Default: "https://annas-archive.org"},
	{Key: KeyAnnasArchiveAPIKey, Kind: KindString, Secret: true},
	{Key: KeyIntakeRoot, Kind: KindString},
	{Key: KeyIntakePollInterval, Kind: KindDuration, Default: "30s"},
	{Key: KeyStagingPollInterval, Kind: KindDuration, Default: "5s"},
	{Key: KeyQualityProfileName, Kind: KindString, Default: "Standard Audiobook"},
	{Key: KeyAllowedLanguages, Kind: KindStringList, Default: "en"},
	{Key: KeyAllowedFormats, Kind: KindStringList, Default: "EPUB,M4B"},
	{Key: KeyEbookFormatPreferences, Kind: KindStringList, Default: "EPUB,AZW3,MOBI,PDF,CBR,CBZ"},
	{Key: KeyMaxAudiobookSizeMB, Kind: KindInt, Default: "1536"},
	{Key: KeyMaxEbookSizeMB, Kind: KindInt, Default: "100"},
}

var specByKey = func() map[string]SettingSpec {
	m := make(map[string]SettingSpec, len(registry))
	for _, s := range registry {
		m[s.Key] = s
	}
	return m
}()

// AllSettings returns a copy of all registered setting specifications.
func AllSettings() []SettingSpec {
	out := make([]SettingSpec, len(registry))
	copy(out, registry)
	return out
}

// LookupSpec returns the SettingSpec for a standardized setting key.
func LookupSpec(key string) (SettingSpec, bool) {
	spec, ok := specByKey[key]
	return spec, ok
}

// OverrideInfo describes whether a setting is currently overridden by an environment variable.
type OverrideInfo struct {
	IsOverridden bool   `json:"isOverridden"`
	OverriddenBy string `json:"overriddenBy"`
	EnvVar       string `json:"envVar"`
}

// Settings holds the effective resolved application configuration.
type Settings struct {
	IntakeRoot             string        `json:"intakeRoot"`
	IntakePollInterval     time.Duration `json:"intakePollInterval"`
	LogLevel               slog.Level    `json:"logLevel"`
	BundleSeriesInLibrary  bool          `json:"bundleSeriesInLibrary"`
	DefaultSearchFormat    string        `json:"defaultSearchFormat"`
	ConvertEbooks          bool          `json:"convertEbooks"`
	EbookTargetFormat      string        `json:"ebookTargetFormat"`
	GoogleBooksAPIKey      string        `json:"-"`
	HardcoverAPIKey        string        `json:"-"`
	OpenLibraryEnabled     bool          `json:"openlibraryEnabled"`
	CompletedDownloadRoot  string        `json:"completedDownloadRoot"`
	LibraryRoot            string        `json:"libraryRoot"`
	ProwlarrURL            string        `json:"prowlarrUrl"`
	ProwlarrAPIKey         string        `json:"-"`
	ProwlarrSyncInterval   time.Duration `json:"prowlarrSyncInterval"`
	AnnasArchiveEnabled    bool          `json:"annasArchiveEnabled"`
	AnnasArchiveBaseURL    string        `json:"annasArchiveBaseUrl"`
	AnnasArchiveAPIKey     string        `json:"-"`
	StagingPollInterval    time.Duration `json:"stagingPollInterval"`
	QualityProfileName     string        `json:"qualityProfileName"`
	AllowedLanguages       []string      `json:"allowedLanguages"`
	AllowedFormats         []string      `json:"allowedFormats"`
	PreferSingleFileM4B    bool          `json:"preferSingleFileM4b"`
	MaxAudiobookSizeMB     int           `json:"maxAudiobookSizeMb"`
	MaxEbookSizeBytes      int64         `json:"maxEbookSizeBytes"`
	EbookFormatPreferences []string      `json:"ebookFormatPreferences"`
}

// ToQualityProfile builds a downloaders.QualityProfile from the resolved settings.
func (s Settings) ToQualityProfile() downloaders.QualityProfile {
	langs := make([]string, len(s.AllowedLanguages))
	copy(langs, s.AllowedLanguages)
	if len(langs) == 0 {
		langs = []string{"en"}
	}
	fmts := make([]string, len(s.AllowedFormats))
	for i, f := range s.AllowedFormats {
		fmts[i] = strings.ToLower(strings.TrimSpace(f))
	}
	return downloaders.QualityProfile{
		ConvertEbooks: s.ConvertEbooks, EbookTargetFormat: s.EbookTargetFormat,
		AllowedLanguages:       langs,
		AllowedFormats:         fmts,
		PreferSingleM4B:        true,
		MaxAudiobookSizeMB:     s.MaxAudiobookSizeMB,
		MaxEbookSizeBytes:      s.MaxEbookSizeBytes,
		EbookFormatPreferences: s.EbookFormatPreferences,
	}
}

// Overrides allows programmatic callers and CLI flags to supply non-DB defaults
// without shadowing environment variable overrides.
type Overrides struct {
	LibraryRoot          string
	ProwlarrURL          string
	ProwlarrAPIKey       string
	ProwlarrSyncInterval time.Duration
	StagingPollInterval  time.Duration
}

// ResolvedSettings pairs effective Settings with per-key override metadata.
type ResolvedSettings struct {
	Settings  Settings
	Overrides map[string]OverrideInfo
}

// BootstrapConfig holds pre-database server/CLI startup configuration resolved from flags + env vars.
type BootstrapConfig struct {
	ConfigDir string
	DBPath    string
	Host      string
	Port      int
}

// ResolveBootstrap resolves startup settings needed before opening the database.
// Environment variables (CALLIMACHUS_CONFIG_DIR, CALLIMACHUS_DATABASE_PATH,
// CALLIMACHUS_HOST, CALLIMACHUS_PORT) take absolute precedence over CLI flags and defaults.
func ResolveBootstrap(configDirFlag, dbPathFlag, hostFlag string, portFlag int, portSet bool) BootstrapConfig {
	cfgDir := strings.TrimSpace(configDirFlag)
	if envVal, _, ok := LookupEnvForSetting(BootstrapKeyConfigDir); ok {
		cfgDir = envVal
	}
	if cfgDir == "" {
		if fi, err := os.Stat("/config"); err == nil && fi.IsDir() {
			cfgDir = "/config"
		} else {
			cfgDir = "."
		}
	}

	dbPath := strings.TrimSpace(dbPathFlag)
	if envVal, _, ok := LookupEnvForSetting(BootstrapKeyDatabasePath); ok {
		dbPath = envVal
	}
	if dbPath == "" {
		if cfgDir != "" && cfgDir != "." {
			dbPath = filepath.Join(cfgDir, "callimachus.db")
		} else {
			dbPath = "callimachus.db"
		}
	}

	host := strings.TrimSpace(hostFlag)
	if envVal, _, ok := LookupEnvForSetting(BootstrapKeyHost); ok {
		host = envVal
	}
	if host == "" {
		host = "0.0.0.0"
	}

	port := portFlag
	if envVal, _, ok := LookupEnvForSetting(BootstrapKeyPort); ok {
		if parsed, err := strconv.Atoi(envVal); err == nil && parsed > 0 {
			port = parsed
		}
	}
	if !portSet && port <= 0 {
		port = 8080
	}

	return BootstrapConfig{
		ConfigDir: cfgDir,
		DBPath:    dbPath,
		Host:      host,
		Port:      port,
	}
}

// ResolveEmbeddedWorker reports whether the main server should run an embedded
// conversion worker. Defaults to true unless CALLIMACHUS_EMBEDDED_WORKER is set to false/0/no/off.
func ResolveEmbeddedWorker() bool {
	if envVal, _, ok := LookupEnvForSetting(BootstrapKeyEmbeddedWorker); ok {
		switch strings.ToLower(strings.TrimSpace(envVal)) {
		case "0", "false", "no", "off":
			return false
		}
	}
	return true
}

// LookupEnvForSetting checks the standardized CALLIMACHUS_{SETTING_NAME} env var for key.
func LookupEnvForSetting(key string) (val string, envName string, ok bool) {
	canonical := EnvVarName(key)
	if v, exists := os.LookupEnv(canonical); exists && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v), canonical, true
	}
	return "", "", false
}

// Load resolves every registered setting using strict precedence:
// Environment Variable (CALLIMACHUS_{SETTING_NAME}) > Caller/CLI Overrides > SQLite settings table > Defaults.
func Load(ctx context.Context, db *database.DB, caller Overrides) (*ResolvedSettings, error) {
	if db == nil {
		return resolveSettings(ctx, nil, caller)
	}
	return resolveSettings(ctx, db, caller)
}

func resolveSettings(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, caller Overrides) (*ResolvedSettings, error) {
	dbValues := make(map[string]string)
	if db != nil {
		rows, err := db.QueryContext(ctx, "SELECT key, value FROM settings")
		if err != nil {
			return nil, fmt.Errorf("load settings from database: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var k, v string
			if scanErr := rows.Scan(&k, &v); scanErr != nil {
				return nil, fmt.Errorf("scan setting row: %w", scanErr)
			}
			dbValues[k] = v
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate settings rows: %w", err)
		}
	}

	callerValues := callerOverridesMap(caller)
	resolvedValues := make(map[string]string, len(registry))
	overrideMap := make(map[string]OverrideInfo, len(registry))

	for _, spec := range registry {
		canonicalEnv := EnvVarName(spec.Key)
		info := OverrideInfo{
			IsOverridden: false,
			OverriddenBy: "",
			EnvVar:       canonicalEnv,
		}

		// 1. Default value
		val := spec.Default
		if spec.Key == KeyLibraryRoot && val == "" {
			val = defaultLibraryPath()
		}

		// 2. Database-stored value
		if dbVal, ok := dbValues[spec.Key]; ok && strings.TrimSpace(dbVal) != "" {
			val = strings.TrimSpace(dbVal)
		}

		// 3. Programmatic / CLI override (when not overridden by env)
		if callerVal, ok := callerValues[spec.Key]; ok && strings.TrimSpace(callerVal) != "" {
			val = strings.TrimSpace(callerVal)
		}

		// 4. Environment variable ALWAYS takes absolute precedence over DB, caller, and defaults
		if envVal, envName, ok := LookupEnvForSetting(spec.Key); ok {
			val = envVal
			info.IsOverridden = true
			info.OverriddenBy = envName
		}

		resolvedValues[spec.Key] = val
		overrideMap[spec.Key] = info
	}

	for _, key := range []string{KeyMaxEbookSizeMB, KeyMaxAudiobookSizeMB} {
		if _, err := validateAndNormalize(specByKey[key], resolvedValues[key]); err != nil {
			return nil, fmt.Errorf("invalid %s: %w", key, err)
		}
	}
	if _, err := validateAndNormalize(specByKey[KeyEbookTargetFormat], resolvedValues[KeyEbookTargetFormat]); err != nil {
		return nil, err
	}
	if _, err := validateAndNormalize(specByKey[KeyDefaultSearchFormat], resolvedValues[KeyDefaultSearchFormat]); err != nil {
		return nil, err
	}
	level, err := parseLogLevel(resolvedValues[KeyLogLevel])
	if err != nil {
		return nil, err
	}
	settings := materializeSettings(resolvedValues)
	settings.LogLevel = level
	return &ResolvedSettings{
		Settings:  settings,
		Overrides: overrideMap,
	}, nil
}

// SaveNonOverridden persists provided setting updates to SQLite, skipping any setting
// currently overridden by an environment variable so env overrides can never be bypassed.
// Returns the updated ResolvedSettings.
func SaveNonOverridden(ctx context.Context, db *database.DB, updates map[string]string, caller Overrides) (*ResolvedSettings, error) {
	if db == nil {
		return nil, errors.New("database is required to save settings")
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin settings tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for key, rawVal := range updates {
		spec, ok := specByKey[key]
		if !ok {
			return nil, fmt.Errorf("unknown setting key: %q", key)
		}
		if _, _, overridden := LookupEnvForSetting(key); overridden {
			// Enforce absolute precedence: never persist mutations for env-overridden settings.
			continue
		}

		normalized, err := validateAndNormalize(spec, rawVal)
		if err != nil {
			return nil, fmt.Errorf("invalid value for %s: %w", key, err)
		}

		_, err = tx.ExecContext(ctx,
			`INSERT INTO settings (key, value, updated_at)
			 VALUES (?, ?, CURRENT_TIMESTAMP)
			 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = CURRENT_TIMESTAMP`,
			key, normalized,
		)
		if err != nil {
			return nil, fmt.Errorf("upsert setting %s: %w", key, err)
		}
	}

	resolved, err := resolveSettings(ctx, tx, caller)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit settings tx: %w", err)
	}

	return resolved, nil
}

// ErrInvalidLogLevel indicates a value outside the four supported severities.
var ErrInvalidLogLevel = errors.New("log_level must be debug, info, warn, or error")

func parseLogLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, ErrInvalidLogLevel
	}
}

func validateAndNormalize(spec SettingSpec, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if spec.Key == KeyLogLevel {
		level, err := parseLogLevel(trimmed)
		return strings.ToLower(level.String()), err
	}
	if spec.Key == KeyEbookTargetFormat {
		target := strings.ToUpper(strings.TrimSpace(raw))
		if target != "EPUB" && target != "AZW3" {
			return "", fmt.Errorf("ebook target must be EPUB or AZW3")
		}
		return target, nil
	}
	if spec.Key == KeyDefaultSearchFormat {
		switch trimmed {
		case "ebook", "audiobook", "both":
			return trimmed, nil
		default:
			return "", errors.New("default_search_format must be ebook, audiobook, or both")
		}
	}
	switch spec.Kind {
	case KindString:
		return trimmed, nil
	case KindInt:
		if trimmed == "" {
			return spec.Default, nil
		}
		v, err := strconv.Atoi(trimmed)
		if err != nil {
			return "", fmt.Errorf("expected integer, got %q", raw)
		}
		if (spec.Key == KeyMaxEbookSizeMB || spec.Key == KeyMaxAudiobookSizeMB) && int64(v) > (1<<63-1)/(1024*1024) {
			return "", fmt.Errorf("size exceeds supported byte range")
		}
		if v < 0 {
			return "", fmt.Errorf("expected non-negative integer, got %d", v)
		}
		return strconv.Itoa(v), nil
	case KindBool:
		if trimmed == "" {
			return spec.Default, nil
		}
		b, err := parseBool(trimmed)
		if err != nil {
			return "", err
		}
		return strconv.FormatBool(b), nil
	case KindDuration:
		if trimmed == "" {
			return spec.Default, nil
		}
		d, err := time.ParseDuration(trimmed)
		if err != nil || d <= 0 {
			return "", fmt.Errorf("expected positive duration (e.g. 5s, 15m, 1h), got %q", raw)
		}
		return d.String(), nil
	case KindStringList:
		if spec.Key == KeyEbookFormatPreferences {
			var items []string
			if err := json.Unmarshal([]byte(trimmed), &items); err != nil || items == nil {
				return "", errors.New("expected an ordered array of ebook formats")
			}
			seen := make(map[string]bool)
			for i, item := range items {
				format := strings.ToUpper(strings.TrimSpace(item))
				switch format {
				case "EPUB", "AZW3", "MOBI", "PDF", "CBR", "CBZ":
				default:
					return "", fmt.Errorf("unsupported ebook format %q", item)
				}
				if seen[format] {
					return "", fmt.Errorf("duplicate ebook format %q", format)
				}
				seen[format] = true
				items[i] = format
			}
			encoded, err := json.Marshal(items)
			return string(encoded), err
		}
		items := parseList(trimmed)
		if spec.Key == KeyAllowedFormats {
			for i := range items {
				items[i] = strings.ToUpper(items[i])
			}
		} else if spec.Key == KeyAllowedLanguages {
			for i := range items {
				items[i] = strings.ToLower(items[i])
			}
		}
		encoded, err := json.Marshal(items)
		if err != nil {
			return "", err
		}
		return string(encoded), nil
	default:
		return trimmed, nil
	}
}

func callerOverridesMap(c Overrides) map[string]string {
	m := make(map[string]string)
	if strings.TrimSpace(c.LibraryRoot) != "" {
		m[KeyLibraryRoot] = c.LibraryRoot
	}
	if strings.TrimSpace(c.ProwlarrURL) != "" {
		m[KeyProwlarrURL] = c.ProwlarrURL
	}
	if strings.TrimSpace(c.ProwlarrAPIKey) != "" {
		m[KeyProwlarrAPIKey] = c.ProwlarrAPIKey
	}
	if c.ProwlarrSyncInterval > 0 {
		m[KeyProwlarrSyncInterval] = c.ProwlarrSyncInterval.String()
	}
	if c.StagingPollInterval > 0 {
		m[KeyStagingPollInterval] = c.StagingPollInterval.String()
	}
	return m
}

func materializeSettings(vals map[string]string) Settings {
	return Settings{
		IntakeRoot:             vals[KeyIntakeRoot],
		IntakePollInterval:     parseDurationOr(vals[KeyIntakePollInterval], 30*time.Second),
		GoogleBooksAPIKey:      vals[KeyGoogleBooksAPIKey],
		HardcoverAPIKey:        vals[KeyHardcoverAPIKey],
		OpenLibraryEnabled:     parseBoolOr(vals[KeyOpenLibraryEnabled], true),
		LibraryRoot:            vals[KeyLibraryRoot],
		CompletedDownloadRoot:  vals[KeyCompletedDownloadRoot],
		ProwlarrURL:            strings.TrimRight(vals[KeyProwlarrURL], "/"),
		ProwlarrAPIKey:         vals[KeyProwlarrAPIKey],
		ProwlarrSyncInterval:   parseDurationOr(vals[KeyProwlarrSyncInterval], time.Hour),
		AnnasArchiveEnabled:    parseBoolOr(vals[KeyAnnasArchiveEnabled], false),
		AnnasArchiveBaseURL:    strings.TrimRight(orDefault(vals[KeyAnnasArchiveBaseURL], "https://annas-archive.org"), "/"),
		AnnasArchiveAPIKey:     vals[KeyAnnasArchiveAPIKey],
		StagingPollInterval:    parseDurationOr(vals[KeyStagingPollInterval], 5*time.Second),
		BundleSeriesInLibrary:  parseBoolOr(vals[KeyBundleSeriesInLibrary], true),
		DefaultSearchFormat:    vals[KeyDefaultSearchFormat],
		ConvertEbooks:          parseBoolOr(vals[KeyConvertEbooks], false),
		EbookTargetFormat:      strings.ToUpper(orDefault(vals[KeyEbookTargetFormat], "EPUB")),
		QualityProfileName:     orDefault(vals[KeyQualityProfileName], "Standard Audiobook"),
		AllowedLanguages:       parseLowerList(vals[KeyAllowedLanguages], []string{"en"}),
		AllowedFormats:         parseUpperList(vals[KeyAllowedFormats], []string{"EPUB", "M4B"}),
		PreferSingleFileM4B:    true,
		MaxAudiobookSizeMB:     parseNonNegIntOr(vals[KeyMaxAudiobookSizeMB], 1536),
		MaxEbookSizeBytes:      int64(parseNonNegIntOr(vals[KeyMaxEbookSizeMB], 100)) * 1024 * 1024,
		EbookFormatPreferences: parseList(strings.ToUpper(vals[KeyEbookFormatPreferences])),
	}
}

func defaultLibraryPath() string {
	if fi, err := os.Stat("/books"); err == nil && fi.IsDir() {
		return "/books"
	}
	return "./books"
}

func orDefault(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return strings.TrimSpace(v)
}

func parseIntOr(v string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
		return n
	}
	return def
}

func parseNonNegIntOr(v string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= 0 {
		return n
	}
	return def
}

func parseBool(v string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "1", "yes", "on":
		return true, nil
	case "false", "0", "no", "off":
		return false, nil
	default:
		return false, fmt.Errorf("expected boolean, got %q", v)
	}
}

func parseBoolOr(v string, def bool) bool {
	b, err := parseBool(v)
	if err != nil {
		return def
	}
	return b
}

func parseDurationOr(v string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(strings.TrimSpace(v)); err == nil && d > 0 {
		return d
	}
	return def
}

func parseList(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []string{}
	}
	if strings.HasPrefix(trimmed, "[") {
		var arr []string
		if err := json.Unmarshal([]byte(trimmed), &arr); err == nil {
			out := make([]string, 0, len(arr))
			for _, item := range arr {
				if s := strings.TrimSpace(item); s != "" {
					out = append(out, s)
				}
			}
			return out
		}
	}
	parts := strings.Split(trimmed, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func parseUpperList(raw string, def []string) []string {
	items := parseList(raw)
	if len(items) == 0 {
		return def
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, strings.ToUpper(it))
	}
	return out
}

func parseLowerList(raw string, def []string) []string {
	items := parseList(raw)
	if len(items) == 0 {
		return def
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, strings.ToLower(it))
	}
	return out
}
