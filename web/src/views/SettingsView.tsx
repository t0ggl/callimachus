import React, { useState, useEffect } from 'react';
import { HiddenLibraryReview } from '../components/HiddenLibraryReview';
import {
  ArrowUp,
  ArrowDown,
  Eye,
  EyeOff,
  Globe,
  Sliders,
  HardDrive,
  RefreshCw,
  CheckCircle2,
  Lock,
  List,
  Save,
  AlertCircle,
} from 'lucide-react';
import {
  IndexerConfig,
  LibrarySettings,
  LogLevel,
  MetadataSettings,
  ProwlarrSettings,
  AnnasArchiveSettings,
  QualityProfile,
  RequestType,
  SettingsOverridesMap,
  FormatType,
  DEFAULT_EBOOK_PREFERENCES,
} from '../types';

export interface SettingsUpdatePayload {
  logLevel?: LogLevel;
  defaultSearchFormat?: RequestType;
  metadata?: Record<string, string>;
  library?: {
    rootPath?: string;
    completedDownloadRoot?: string;
    intakeRoot?: string;
    intakePollInterval?: string;
    stagingPollInterval?: string;
    bundleSeriesInLibrary?: boolean;
  };
  prowlarr?: {
    url?: string;
    apiKey?: string;
    syncInterval?: string;
  };
  annasArchive?: {
    enabled?: boolean;
    baseUrl?: string;
    apiKey?: string;
  };
  qualityProfile?: {
    name?: string;
    allowedLanguages?: string[];
    allowedFormats?: FormatType[];
    ebookFormatPreferences?: FormatType[];
    convertEbooks?: boolean;
    ebookTargetFormat?: 'EPUB' | 'AZW3';
    maxAudiobookSizeMb?: number;
    maxEbookSizeBytes?: number;
  };
}

interface SettingsViewProps {
  indexers: IndexerConfig[];
  logLevel?: LogLevel;
  defaultSearchFormat?: RequestType;
  metadata?: MetadataSettings;
  librarySettings?: LibrarySettings;
  prowlarrSettings?: ProwlarrSettings;
  annasArchiveSettings?: AnnasArchiveSettings;
  qualityProfile: QualityProfile;
  overrides?: SettingsOverridesMap;
  onSyncIndexers?: () => void | Promise<void>;
  onSaveSettings?: (payload: SettingsUpdatePayload) => Promise<void>;
  onCatalogChanged?: () => void;
}

const DEFAULT_LIBRARY: LibrarySettings = {
  rootPath: './books',
  stagingPollInterval: '5s',
  bundleSeriesInLibrary: true,
};

const DEFAULT_PROWLARR: ProwlarrSettings = {
  url: '',
  apiKey: '',
  apiKeyConfigured: false,
  syncInterval: '1h0m0s',
};

const DEFAULT_ANNAS_ARCHIVE: AnnasArchiveSettings = {
  enabled: false,
  baseUrl: 'https://annas-archive.org',
  apiKey: '',
  apiKeyConfigured: false,
};

type ApiKeySettingKey = 'prowlarr_api_key' | 'annas_archive_api_key' | 'google_books_api_key' | 'hardcover_api_key';
type MetadataApiKey = 'google_books_api_key' | 'hardcover_api_key';

const readMetadataKey = (meta: MetadataSettings | undefined, key: MetadataApiKey): string => {
  const val = meta?.[key];
  return typeof val === 'string' ? val : '';
};

export const SettingsView: React.FC<SettingsViewProps> = ({
  indexers: initialIndexers,
  logLevel: initialLogLevel = 'info',
  defaultSearchFormat: initialDefaultSearchFormat = 'ebook',
  metadata: initialMetadata,
  librarySettings: initialLibrary = DEFAULT_LIBRARY,
  prowlarrSettings: initialProwlarr = DEFAULT_PROWLARR,
  annasArchiveSettings: initialAnnasArchive = DEFAULT_ANNAS_ARCHIVE,
  qualityProfile: initialQuality,
  overrides = {},
  onSyncIndexers,
  onSaveSettings,
  onCatalogChanged,
}) => {
  const [activeTab, setActiveTab] = useState<'indexers' | 'library' | 'quality' | 'logging'>('indexers');
  const [isSyncing, setIsSyncing] = useState(false);
  const [syncSuccess, setSyncSuccess] = useState(false);

  const [logLevel, setLogLevel] = useState(initialLogLevel);
  const [defaultSearchFormat, setDefaultSearchFormat] = useState(initialDefaultSearchFormat);
  const [isSaving, setIsSaving] = useState(false);
  const [saveSuccess, setSaveSuccess] = useState(false);
  const [saveError, setSaveError] = useState<string | null>(null);

  const [indexers, setIndexers] = useState<IndexerConfig[]>(initialIndexers);
  const [librarySettings, setLibrarySettings] = useState<LibrarySettings>(initialLibrary);
  const [prowlarrSettings, setProwlarrSettings] = useState<ProwlarrSettings>(initialProwlarr);
  const [prowlarrApiKey, setProwlarrApiKey] = useState(initialProwlarr.apiKey ?? '');
  const [baselineProwlarrApiKey, setBaselineProwlarrApiKey] = useState(initialProwlarr.apiKey ?? '');
  const [annasArchiveSettings, setAnnasArchiveSettings] = useState<AnnasArchiveSettings>(initialAnnasArchive);
  const [annasArchiveApiKey, setAnnasArchiveApiKey] = useState(initialAnnasArchive.apiKey ?? '');
  const [baselineAnnasArchiveApiKey, setBaselineAnnasArchiveApiKey] = useState(initialAnnasArchive.apiKey ?? '');
  const [metadataKeys, setMetadataKeys] = useState<Record<MetadataApiKey, string>>(() => ({
    google_books_api_key: readMetadataKey(initialMetadata, 'google_books_api_key'),
    hardcover_api_key: readMetadataKey(initialMetadata, 'hardcover_api_key'),
  }));
  const [baselineMetadataKeys, setBaselineMetadataKeys] = useState<Record<MetadataApiKey, string>>(() => ({
    google_books_api_key: readMetadataKey(initialMetadata, 'google_books_api_key'),
    hardcover_api_key: readMetadataKey(initialMetadata, 'hardcover_api_key'),
  }));
  const [visibleKeys, setVisibleKeys] = useState<Record<ApiKeySettingKey, boolean>>({
    prowlarr_api_key: false,
    annas_archive_api_key: false,
    google_books_api_key: false,
    hardcover_api_key: false,
  });
  const [openLibraryEnabled, setOpenLibraryEnabled] = useState<boolean>(
    initialMetadata?.openlibrary_enabled ?? true
  );
  const [connectionTests, setConnectionTests] = useState<Record<string, { pending: boolean; ok?: boolean; message?: string }>>({});

  const [qualityProfile, setQualityProfile] = useState<QualityProfile>({
    ...initialQuality,
    allowedLanguages: initialQuality.allowedLanguages ?? ['en'],
    allowedFormats: initialQuality.allowedFormats ?? ['EPUB', 'M4B'],
    maxAudiobookSizeMb: initialQuality.maxAudiobookSizeMb ?? 1536,
    maxEbookSizeBytes: initialQuality.maxEbookSizeBytes ?? 100 * 1024 * 1024,
    ebookFormatPreferences: initialQuality.ebookFormatPreferences ?? DEFAULT_EBOOK_PREFERENCES,
    convertEbooks: initialQuality.convertEbooks ?? false,
    ebookTargetFormat: initialQuality.ebookTargetFormat ?? 'EPUB',
  });
  const [languagesInput, setLanguagesInput] = useState(
    (initialQuality.allowedLanguages ?? ['en']).join(', ')
  );


  useEffect(() => {
    setIndexers(initialIndexers);
  }, [initialIndexers]);

  useEffect(() => {
    setOpenLibraryEnabled(initialMetadata?.openlibrary_enabled ?? true);
    const nextMeta = {
      google_books_api_key: readMetadataKey(initialMetadata, 'google_books_api_key'),
      hardcover_api_key: readMetadataKey(initialMetadata, 'hardcover_api_key'),
    };
    setMetadataKeys(nextMeta);
    setBaselineMetadataKeys(nextMeta);
  }, [initialMetadata]);

  useEffect(() => {
    setLibrarySettings(initialLibrary);
  }, [initialLibrary]);

  useEffect(() => {
    setProwlarrSettings(initialProwlarr);
    const nextKey = initialProwlarr.apiKey ?? '';
    setProwlarrApiKey(nextKey);
    setBaselineProwlarrApiKey(nextKey);
  }, [initialProwlarr]);

  useEffect(() => {
    const langs = initialQuality.allowedLanguages ?? ['en'];
    setQualityProfile({
      ...initialQuality,
      allowedLanguages: langs,
      allowedFormats: initialQuality.allowedFormats ?? ['EPUB', 'M4B'],
      maxAudiobookSizeMb: initialQuality.maxAudiobookSizeMb ?? 1536,
      maxEbookSizeBytes: initialQuality.maxEbookSizeBytes ?? 100 * 1024 * 1024,
      ebookFormatPreferences: initialQuality.ebookFormatPreferences ?? DEFAULT_EBOOK_PREFERENCES,
      convertEbooks: initialQuality.convertEbooks ?? false,
      ebookTargetFormat: initialQuality.ebookTargetFormat ?? 'EPUB',
    });
    setLanguagesInput(langs.join(', '));
  }, [initialQuality]);

  useEffect(() => {
    setLogLevel(initialLogLevel);
  }, [initialLogLevel]);

  useEffect(() => {
    setDefaultSearchFormat(initialDefaultSearchFormat);
  }, [initialDefaultSearchFormat]);

  const isOverridden = (key: string): boolean => Boolean(overrides[key]?.isOverridden);
  const searchFormatLocked = isOverridden('default_search_format');
  const allowedFormatsLocked = isOverridden('allowed_formats');
  const formatPrioritiesLocked = isOverridden('ebook_format_preferences');
  const formatPreferences = qualityProfile.ebookFormatPreferences ?? [];
  const ebookFormats = [...new Set([...formatPreferences, ...DEFAULT_EBOOK_PREFERENCES])]
    .filter((format) => DEFAULT_EBOOK_PREFERENCES.includes(format));
  const enabledEbookFormats = ebookFormats.filter((format) => qualityProfile.allowedFormats.includes(format));
  const disabledEbookFormats = ebookFormats.filter((format) => !qualityProfile.allowedFormats.includes(format));
  const rankedDisabledFormats = disabledEbookFormats.filter((format) => formatPreferences.includes(format));

  const toggleEbookFormat = (format: FormatType, enabled: boolean) => {
    setQualityProfile((prev) => ({
      ...prev,
      allowedFormats: enabled
        ? prev.allowedFormats.filter((item) => item !== format)
        : [...prev.allowedFormats, format],
      ebookFormatPreferences: [
        ...enabledEbookFormats.filter((item) => item !== format),
        format,
        ...rankedDisabledFormats.filter((item) => item !== format),
      ],
    }));
  };

  const moveEbookFormat = (index: number, direction: -1 | 1) => {
    const next = [...enabledEbookFormats];
    [next[index], next[index + direction]] = [next[index + direction], next[index]];
    setQualityProfile((prev) => ({
      ...prev,
      ebookFormatPreferences: [...next, ...rankedDisabledFormats],
    }));
  };

  const overriddenEnvVars = Object.entries(overrides)
    .filter(([, info]) => info?.isOverridden)
    .map(([key, info]) => info.overriddenBy || info.envVar || key)
    .sort();
  const overriddenCount = overriddenEnvVars.length;

  const OverrideNote: React.FC<{ settingKey: string }> = ({ settingKey }) => {
    const info = overrides[settingKey];
    if (!info?.isOverridden) return null;
    return (
      <p
        id={`override-note-${settingKey}`}
        data-testid={`override-note-${settingKey}`}
        className="mt-1.5 flex items-center gap-1.5 text-[11px] text-amber-300/90"
      >
        <Lock className="w-3 h-3 shrink-0 text-amber-400" />
        <span>
          Managed via environment variable <code className="font-mono font-semibold text-amber-200">{info.overriddenBy}</code> and cannot be modified here.
        </span>
      </p>
    );
  };

  const OverrideBadge: React.FC<{ settingKey: string }> = ({ settingKey }) => {
    const info = overrides[settingKey];
    if (!info?.isOverridden) return null;
    return (
      <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded-sm bg-amber-950/60 border border-amber-800/60 text-[10px] font-mono text-amber-300">
        <Lock className="w-2.5 h-2.5" />
        {info.overriddenBy}
      </span>
    );
  };

  const inputClass = (locked: boolean) =>
    `w-full px-3 py-2 bg-zinc-950 border border-zinc-800 rounded-md text-zinc-200 text-xs focus:outline-hidden focus:border-blue-500/70 transition-colors ${
      locked ? 'opacity-60 cursor-not-allowed bg-zinc-900/50 text-zinc-400' : ''
    }`;

  const toggleKeyVisibility = (key: ApiKeySettingKey) => {
    setVisibleKeys((prev) => ({ ...prev, [key]: !prev[key] }));
  };

  const renderApiKeyInput = ({
    id,
    settingKey,
    label,
    value,
    onChange,
    placeholder,
    ariaDescribedBy,
  }: {
    id: string;
    settingKey: ApiKeySettingKey;
    label: string;
    value: string;
    onChange: (next: string) => void;
    placeholder: string;
    ariaDescribedBy?: string;
  }) => {
    const locked = isOverridden(settingKey);
    const revealed = visibleKeys[settingKey];
    const describedBy =
      [ariaDescribedBy, locked ? `override-note-${settingKey}` : undefined].filter(Boolean).join(' ') || undefined;

    return (
      <div className="relative">
        <input
          id={id}
          type={revealed ? 'text' : 'password'}
          autoComplete="off"
          spellCheck={false}
          value={value}
          disabled={locked}
          placeholder={placeholder}
          aria-describedby={describedBy}
          onChange={(e) => onChange(e.target.value)}
          className={`${inputClass(locked)} pr-9 ${revealed ? 'font-mono' : ''}`}
        />
        <button
          type="button"
          onClick={() => toggleKeyVisibility(settingKey)}
          aria-label={revealed ? `Hide ${label}` : `Show ${label}`}
          aria-pressed={revealed}
          aria-controls={id}
          title={revealed ? `Hide ${label}` : `Show ${label}`}
          className="absolute inset-y-0 right-0 flex items-center px-2.5 text-zinc-400 hover:text-zinc-200 rounded-r-md transition-colors focus-visible:outline focus-visible:outline-2 focus-visible:outline-blue-400"
        >
          {revealed ? (
            <EyeOff className="w-3.5 h-3.5" aria-hidden="true" />
          ) : (
            <Eye className="w-3.5 h-3.5" aria-hidden="true" />
          )}
        </button>
      </div>
    );
  };

  const splitList = (val: string) =>
    val
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean);

  const handleSave = async () => {
    setIsSaving(true);
    setSaveSuccess(false);
    setSaveError(null);

    const metadataPayload: Record<string, string> = {};
    for (const key of ['google_books_api_key', 'hardcover_api_key'] as const) {
      if (!isOverridden(key)) {
        const trimmed = metadataKeys[key].trim();
        if (trimmed !== baselineMetadataKeys[key].trim()) {
          metadataPayload[key] = trimmed;
        }
      }
    }
    if (!isOverridden('openlibrary_enabled')) {
      metadataPayload.openlibrary_enabled = String(openLibraryEnabled);
    }

    const trimmedProwlarrKey = prowlarrApiKey.trim();
    const prowlarrKeyChanged =
      !isOverridden('prowlarr_api_key') && trimmedProwlarrKey !== baselineProwlarrApiKey.trim();

    const trimmedAnnasKey = annasArchiveApiKey.trim();
    const annasKeyChanged =
      !isOverridden('annas_archive_api_key') && trimmedAnnasKey !== baselineAnnasArchiveApiKey.trim();
    const annasPayload = {
      ...(!isOverridden('annas_archive_enabled') ? { enabled: annasArchiveSettings.enabled } : {}),
      ...(!isOverridden('annas_archive_base_url') ? { baseUrl: annasArchiveSettings.baseUrl } : {}),
      ...(annasKeyChanged ? { apiKey: trimmedAnnasKey } : {}),
    };

    const payload: SettingsUpdatePayload = {
      ...(!isOverridden('log_level') && logLevel !== initialLogLevel ? { logLevel } : {}),
      ...(!searchFormatLocked && defaultSearchFormat !== initialDefaultSearchFormat ? { defaultSearchFormat } : {}),
      metadata: metadataPayload,
      library: {
        ...(!isOverridden("completed_download_root") ? { completedDownloadRoot: librarySettings.completedDownloadRoot ?? "" } : {}),
        ...(!isOverridden('intake_root') ? { intakeRoot: librarySettings.intakeRoot ?? '' } : {}),
        ...(!isOverridden('intake_poll_interval')
          ? { intakePollInterval: librarySettings.intakePollInterval ?? '30s' }
          : {}),
        ...(!isOverridden('library_root') ? { rootPath: librarySettings.rootPath } : {}),
        ...(!isOverridden('staging_poll_interval')
          ? { stagingPollInterval: librarySettings.stagingPollInterval }
          : {}),
        ...(!isOverridden('bundle_series_in_library')
          ? { bundleSeriesInLibrary: librarySettings.bundleSeriesInLibrary ?? true }
          : {}),
      },
      prowlarr: {
        ...(!isOverridden('prowlarr_url') ? { url: prowlarrSettings.url } : {}),
        ...(prowlarrKeyChanged ? { apiKey: trimmedProwlarrKey } : {}),
        ...(!isOverridden('prowlarr_sync_interval')
          ? { syncInterval: prowlarrSettings.syncInterval }
          : {}),
      },
      ...(Object.keys(annasPayload).length > 0 ? { annasArchive: annasPayload } : {}),
      qualityProfile: {
        ...(!isOverridden('convert_ebooks') ? { convertEbooks: qualityProfile.convertEbooks } : {}),
        ...(!isOverridden('ebook_target_format') ? { ebookTargetFormat: qualityProfile.ebookTargetFormat } : {}),
        ...(!isOverridden('allowed_languages')
          ? { allowedLanguages: splitList(languagesInput) }
          : {}),
        ...(!isOverridden('allowed_formats')
          ? { allowedFormats: qualityProfile.allowedFormats }
          : {}),
        ...(!isOverridden('ebook_format_preferences')
          ? { ebookFormatPreferences: qualityProfile.ebookFormatPreferences }
          : {}),
        ...(!isOverridden('max_ebook_size_mb')
          ? { maxEbookSizeBytes: qualityProfile.maxEbookSizeBytes }
          : {}),
        ...(!isOverridden('max_audiobook_size_mb')
          ? { maxAudiobookSizeMb: qualityProfile.maxAudiobookSizeMb }
          : {}),
      },
    };

    try {
      if (onSaveSettings) {
        await onSaveSettings(payload);
        if (prowlarrKeyChanged) {
          setProwlarrApiKey(trimmedProwlarrKey);
          setBaselineProwlarrApiKey(trimmedProwlarrKey);
        }
        if (annasKeyChanged) {
          setAnnasArchiveApiKey(trimmedAnnasKey);
          setBaselineAnnasArchiveApiKey(trimmedAnnasKey);
        }
        const nextMeta = {
          google_books_api_key: !isOverridden('google_books_api_key')
            ? metadataKeys.google_books_api_key.trim()
            : baselineMetadataKeys.google_books_api_key,
          hardcover_api_key: !isOverridden('hardcover_api_key')
            ? metadataKeys.hardcover_api_key.trim()
            : baselineMetadataKeys.hardcover_api_key,
        };
        setMetadataKeys((prev) => ({
          ...prev,
          google_books_api_key: nextMeta.google_books_api_key,
          hardcover_api_key: nextMeta.hardcover_api_key,
        }));
        setBaselineMetadataKeys(nextMeta);
      } else {
        const res = await fetch('/api/settings', {
          method: 'PUT',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(payload),
        });
        if (!res.ok) {
          const data = await res.json().catch(() => ({}));
          throw new Error(data.error || 'Failed to save settings');
        }
        const saved = await res.json().catch(() => null);
        if (saved?.prowlarr) {
          setProwlarrSettings(saved.prowlarr);
          const nextProwlarr = saved.prowlarr.apiKey ?? '';
          setProwlarrApiKey(nextProwlarr);
          setBaselineProwlarrApiKey(nextProwlarr);
        }
        if (saved?.annasArchive) {
          setAnnasArchiveSettings(saved.annasArchive);
          const nextAnnas = saved.annasArchive.apiKey ?? '';
          setAnnasArchiveApiKey(nextAnnas);
          setBaselineAnnasArchiveApiKey(nextAnnas);
        }
        if (saved?.metadata) {
          const nextMeta = {
            google_books_api_key: readMetadataKey(saved.metadata, 'google_books_api_key'),
            hardcover_api_key: readMetadataKey(saved.metadata, 'hardcover_api_key'),
          };
          setMetadataKeys(nextMeta);
          setBaselineMetadataKeys(nextMeta);
        }
      }
      setSaveSuccess(true);
      setTimeout(() => setSaveSuccess(false), 3000);
    } catch (err: any) {
      setSaveError(err?.message || 'Failed to save settings');
    } finally {
      setIsSaving(false);
    }
  };

  const handleSync = async () => {
    setIsSyncing(true);
    setSyncSuccess(false);
    setSaveError(null);
    try {
      if (onSyncIndexers) await onSyncIndexers();
      else {
        const response = await fetch('/api/settings/prowlarr/sync', { method: 'POST' });
        if (!response.ok) throw new Error('Prowlarr sync failed. Check the URL and API key, then try again.');
      }
      setSyncSuccess(true);
    } catch (err) {
      setSaveError(err instanceof Error ? err.message : 'Prowlarr sync failed');
    } finally {
      setIsSyncing(false);
    }
  };

  const testConnection = async (service: string) => {
    setConnectionTests(prev => ({ ...prev, [service]: { pending: true } }));
    const payload = service === 'prowlarr'
      ? { url: prowlarrSettings.url, apiKey: prowlarrApiKey }
      : service === 'openlibrary'
      ? {}
      : { apiKey: metadataKeys[service === 'google-books' ? 'google_books_api_key' : 'hardcover_api_key'] || '' };
    try {
      const response = await fetch(`/api/settings/${service}/test`, {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload),
      });
      const data = await response.json();
      setConnectionTests(prev => ({ ...prev, [service]: { pending: false, ok: response.ok, message: data.message } }));
    } catch {
      setConnectionTests(prev => ({ ...prev, [service]: { pending: false, ok: false, message: 'Unable to test connection. Check your network and retry.' } }));
    }
  };

  const connectionControl = (service: string, label: string) => (
    <div className="space-y-2">
      <button type="button" aria-label={`Test ${label} connection`} disabled={connectionTests[service]?.pending}
        onClick={() => void testConnection(service)}
        className="px-3.5 py-2 bg-zinc-800 hover:bg-zinc-700 disabled:opacity-60 text-zinc-100 border border-zinc-700 rounded-md text-xs font-medium focus-visible:outline focus-visible:outline-2 focus-visible:outline-blue-400">
        {connectionTests[service]?.pending ? 'Testing…' : 'Test connection'}
      </button>
      <p role="status" aria-live="polite" className={`text-xs ${connectionTests[service]?.ok ? 'text-emerald-300' : 'text-rose-300'}`}>
        {connectionTests[service]?.message}
      </p>
    </div>
  );

  const toggleIndexer = (id: string) => {
    setIndexers((prev) =>
      prev.map((idx) => (idx.id === id ? { ...idx, enabled: !idx.enabled } : idx))
    );
  };

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="border-b border-zinc-800 pb-4 flex flex-col sm:flex-row sm:items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-bold tracking-tight text-white">System Settings</h1>
          <p className="text-xs text-zinc-400 mt-0.5">
            Configure external metadata indexers, library storage, and conversion quality profiles
          </p>
        </div>

        <div className="flex items-center gap-3">
          {overriddenCount > 0 && (
            <div className="relative group inline-flex">
              <span
                data-testid="env-override-summary"
                tabIndex={0}
                aria-describedby="env-override-tooltip"
                className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-md bg-amber-950/50 border border-amber-800/60 text-xs text-amber-300 cursor-default focus:outline-hidden focus:ring-2 focus:ring-amber-500/50"
              >
                <Lock className="w-3.5 h-3.5 text-amber-400" />
                {overriddenCount} env {overriddenCount === 1 ? 'override' : 'overrides'} active
              </span>
              <div
                id="env-override-tooltip"
                role="tooltip"
                data-testid="env-override-tooltip"
                className="pointer-events-none absolute right-0 top-full mt-1.5 z-50 w-max max-w-xs rounded-md border border-zinc-700 bg-zinc-900 px-3 py-2 text-[11px] text-zinc-200 shadow-lg opacity-0 invisible group-hover:opacity-100 group-hover:visible group-focus-within:opacity-100 group-focus-within:visible transition-opacity"
              >
                <p className="font-medium text-amber-300 mb-1">
                  Active environment {overriddenCount === 1 ? 'override' : 'overrides'}:
                </p>
                <ul className="space-y-0.5 font-mono text-[10px] text-zinc-300">
                  {overriddenEnvVars.map((envVar) => (
                    <li key={envVar}>{envVar}</li>
                  ))}
                </ul>
              </div>
            </div>
          )}
          <button
            type="button"
            onClick={handleSave}
            disabled={isSaving}
            data-testid="save-settings-btn"
            className="px-3.5 py-1.5 bg-blue-600 hover:bg-blue-500 disabled:bg-blue-800 disabled:opacity-70 text-white rounded-md text-xs font-medium flex items-center gap-1.5 transition-colors shadow-sm"
          >
            <Save className="w-3.5 h-3.5" />
            {isSaving ? 'Saving...' : 'Save Settings'}
          </button>
        </div>
      </div>

      {saveSuccess && (
        <div
          data-testid="settings-save-success"
          className="p-3 bg-emerald-950/60 border border-emerald-800 text-emerald-300 text-xs rounded-lg flex items-center gap-2"
        >
          <CheckCircle2 className="w-4 h-4 text-emerald-400 shrink-0" />
          Settings saved successfully.
        </div>
      )}

      {saveError && (
        <div
          data-testid="settings-save-error"
          className="p-3 bg-rose-950/60 border border-rose-800 text-rose-300 text-xs rounded-lg flex items-center gap-2"
        >
          <AlertCircle className="w-4 h-4 text-rose-400 shrink-0" />
          {saveError}
        </div>
      )}

      {/* Tabs */}
      <div className="flex bg-zinc-900 border border-zinc-800 rounded-lg p-0.5 text-xs font-medium w-full sm:w-auto overflow-x-auto">
        <button
          type="button"
          onClick={() => setActiveTab('indexers')}
          data-testid="tab-settings-indexers"
          className={`px-3 py-1.5 rounded-md flex items-center gap-2 whitespace-nowrap transition-colors ${
            activeTab === 'indexers' ? 'bg-zinc-800 text-white' : 'text-zinc-400 hover:text-zinc-200'
          }`}
        >
          <Globe className="w-3.5 h-3.5 text-blue-400" />
          Indexers & Metadata
        </button>

        <button
          type="button"
          onClick={() => setActiveTab('library')}
          data-testid="tab-settings-library"
          className={`px-3 py-1.5 rounded-md flex items-center gap-2 whitespace-nowrap transition-colors ${
            activeTab === 'library' ? 'bg-zinc-800 text-white' : 'text-zinc-400 hover:text-zinc-200'
          }`}
        >
          <HardDrive className="w-3.5 h-3.5 text-amber-400" />
          Library & Storage
        </button>
        <button
          type="button"
          onClick={() => setActiveTab('quality')}
          data-testid="tab-settings-quality"
          className={`px-3 py-1.5 rounded-md flex items-center gap-2 whitespace-nowrap transition-colors ${
            activeTab === 'quality' ? 'bg-zinc-800 text-white' : 'text-zinc-400 hover:text-zinc-200'
          }`}
        >
          <Sliders className="w-3.5 h-3.5 text-purple-400" />
          Quality & Profiles
        </button>
        <button
          type="button"
          onClick={() => setActiveTab('logging')}
          className={`px-3 py-1.5 rounded-md flex items-center gap-2 whitespace-nowrap transition-colors ${
            activeTab === 'logging' ? 'bg-zinc-800 text-white' : 'text-zinc-400 hover:text-zinc-200'
          }`}
        >
          <List className="w-3.5 h-3.5" />
          Logging
        </button>
      </div>

      {activeTab === 'logging' && (
        <div className="bg-zinc-900 border border-zinc-800 rounded-xl p-6 max-w-2xl">
          <label htmlFor="log-level" className="block text-xs text-zinc-400 font-medium mb-1">
            Log Level
          </label>
          <select
            id="log-level"
            value={logLevel}
            onChange={(event) => setLogLevel(event.target.value as LogLevel)}
            disabled={isOverridden('log_level')}
            aria-describedby={isOverridden('log_level') ? 'log-level-help override-note-log_level' : 'log-level-help'}
            className={inputClass(isOverridden('log_level'))}
          >
            <option value="debug">Debug</option>
            <option value="info">Info</option>
            <option value="warn">Warn</option>
            <option value="error">Error</option>
          </select>
          <p id="log-level-help" className="text-xs text-zinc-400 mt-1.5">
            Minimum severity for server logs. Changes take effect when you save.
          </p>
          <OverrideNote settingKey="log_level" />
        </div>
      )}

      {/* TAB 1: INDEXERS & PROWLARR */}
      {activeTab === 'indexers' && (
        <div className="space-y-4">
          <div className="bg-zinc-900 border border-zinc-800 rounded-xl p-5 space-y-5">
            <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3">
              <div>
                <h3 className="text-sm font-semibold text-zinc-100 flex items-center gap-2">
                  <Globe className="w-4 h-4 text-blue-400" />
                  Prowlarr Integration
                </h3>
                <p className="text-xs text-zinc-400 mt-0.5">
                  Automatically synchronizes Torznab and Newznab indexers directly from your Prowlarr instance
                </p>
              </div>
              <button
                type="button"
                onClick={handleSync}
                data-testid="prowlarr-sync-btn"
                disabled={isSyncing}
                className="px-3.5 py-1.5 bg-zinc-800 hover:bg-zinc-700 disabled:opacity-60 text-zinc-100 border border-zinc-700 rounded-md text-xs font-medium flex items-center gap-1.5 transition-colors"
              >
                <RefreshCw className={`w-3.5 h-3.5 ${isSyncing ? 'animate-spin' : ''}`} />
                {isSyncing ? 'Syncing...' : 'Sync Prowlarr Indexers'}
              </button>
            </div>

            {connectionControl('prowlarr', 'Prowlarr')}

            <div className="grid grid-cols-1 md:grid-cols-3 gap-4 text-xs pt-2 border-t border-zinc-800/80">
              <div>
                <div className="flex items-center justify-between mb-1">
                  <label htmlFor="prowlarr-url" className="block text-zinc-400 font-medium">
                    Prowlarr URL
                  </label>
                  <OverrideBadge settingKey="prowlarr_url" />
                </div>
                <input
                  id="prowlarr-url"
                  type="url"
                  placeholder="http://prowlarr:9696"
                  value={prowlarrSettings.url}
                  disabled={isOverridden('prowlarr_url')}
                  onChange={(e) =>
                    setProwlarrSettings((prev) => ({ ...prev, url: e.target.value }))
                  }
                  className={inputClass(isOverridden('prowlarr_url'))}
                />
                <OverrideNote settingKey="prowlarr_url" />
              </div>

              <div>
                <div className="flex items-center justify-between mb-1">
                  <label htmlFor="prowlarr-api-key" className="block text-zinc-400 font-medium">
                    Prowlarr API Key
                  </label>
                  <OverrideBadge settingKey="prowlarr_api_key" />
                </div>
                {renderApiKeyInput({
                  id: 'prowlarr-api-key',
                  settingKey: 'prowlarr_api_key',
                  label: 'Prowlarr API Key',
                  value: prowlarrApiKey,
                  onChange: setProwlarrApiKey,
                  placeholder: 'Enter API key',
                })}
                <OverrideNote settingKey="prowlarr_api_key" />
              </div>

              <div>
                <div className="flex items-center justify-between mb-1">
                  <label htmlFor="prowlarr-sync-interval" className="block text-zinc-400 font-medium">
                    Prowlarr Sync Interval
                  </label>
                  <OverrideBadge settingKey="prowlarr_sync_interval" />
                </div>
                <input
                  id="prowlarr-sync-interval"
                  type="text"
                  placeholder="1h0m0s"
                  value={prowlarrSettings.syncInterval}
                  disabled={isOverridden('prowlarr_sync_interval')}
                  onChange={(e) =>
                    setProwlarrSettings((prev) => ({ ...prev, syncInterval: e.target.value }))
                  }
                  className={inputClass(isOverridden('prowlarr_sync_interval'))}
                />
                <OverrideNote settingKey="prowlarr_sync_interval" />
              </div>
            </div>
          </div>

          {/* Anna's Archive Integration Card */}
          <div className="bg-zinc-900 border border-zinc-800 rounded-xl p-5 space-y-4">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div>
                <h3 className="text-sm font-semibold text-zinc-100 flex items-center gap-2">
                  <Globe className="w-4 h-4 text-emerald-400" />
                  Anna&apos;s Archive
                </h3>
                <p className="text-xs text-zinc-400 mt-0.5">
                  Search and download books directly from Anna&apos;s Archive with optional fast-download API key
                </p>
              </div>
              <div className="flex items-center gap-2">
                <OverrideBadge settingKey="annas_archive_enabled" />
                <label
                  htmlFor="annas-archive-enabled"
                  className={`flex items-center gap-2 text-xs text-zinc-200 font-medium ${
                    isOverridden('annas_archive_enabled') ? 'opacity-60 cursor-not-allowed' : 'cursor-pointer'
                  }`}
                >
                  <input
                    id="annas-archive-enabled"
                    type="checkbox"
                    checked={annasArchiveSettings.enabled}
                    disabled={isOverridden('annas_archive_enabled')}
                    onChange={(e) =>
                      setAnnasArchiveSettings((prev) => ({ ...prev, enabled: e.target.checked }))
                    }
                    className="rounded border-zinc-700 bg-zinc-950 text-emerald-500 focus:ring-emerald-500 disabled:opacity-60"
                  />
                  Enable
                </label>
              </div>
            </div>
            <OverrideNote settingKey="annas_archive_enabled" />

            <div className="grid grid-cols-1 md:grid-cols-2 gap-4 text-xs pt-2 border-t border-zinc-800/80">
              <div>
                <div className="flex items-center justify-between mb-1">
                  <label htmlFor="annas-archive-base-url" className="block text-zinc-400 font-medium">
                    Anna&apos;s Archive Base URL
                  </label>
                  <OverrideBadge settingKey="annas_archive_base_url" />
                </div>
                <input
                  id="annas-archive-base-url"
                  type="url"
                  placeholder="https://annas-archive.org"
                  value={annasArchiveSettings.baseUrl}
                  disabled={isOverridden('annas_archive_base_url')}
                  onChange={(e) =>
                    setAnnasArchiveSettings((prev) => ({ ...prev, baseUrl: e.target.value }))
                  }
                  className={inputClass(isOverridden('annas_archive_base_url'))}
                />
                <OverrideNote settingKey="annas_archive_base_url" />
              </div>

              <div>
                <div className="flex items-center justify-between mb-1">
                  <label htmlFor="annas-archive-api-key" className="block text-zinc-400 font-medium">
                    Fast-Download API Key (Optional)
                  </label>
                  <OverrideBadge settingKey="annas_archive_api_key" />
                </div>
                {renderApiKeyInput({
                  id: 'annas-archive-api-key',
                  settingKey: 'annas_archive_api_key',
                  label: "Anna's Archive API Key",
                  value: annasArchiveApiKey,
                  onChange: setAnnasArchiveApiKey,
                  placeholder: 'Optional fast-download key',
                })}
                <OverrideNote settingKey="annas_archive_api_key" />
              </div>
            </div>
          </div>

          <section aria-label="Metadata providers" className="space-y-4">
            <h2 className="text-sm font-semibold text-zinc-100">Metadata providers</h2>
            <section aria-label="OpenLibrary" className="bg-zinc-900 border border-zinc-800 rounded-xl p-5 space-y-3">
              <div className="flex items-center justify-between gap-2">
                <h3 className="text-sm font-semibold text-zinc-100">OpenLibrary</h3>
                <OverrideBadge settingKey="openlibrary_enabled" />
              </div>
              <div className="max-w-lg space-y-1.5">
                <label
                  htmlFor="openlibrary_enabled"
                  className={`flex items-center gap-2.5 text-xs text-zinc-200 font-medium ${
                    isOverridden('openlibrary_enabled') ? 'opacity-60 cursor-not-allowed' : 'cursor-pointer'
                  }`}
                >
                  <input
                    id="openlibrary_enabled"
                    type="checkbox"
                    checked={openLibraryEnabled}
                    disabled={isOverridden('openlibrary_enabled')}
                    aria-describedby={
                      isOverridden('openlibrary_enabled')
                        ? 'openlibrary-help override-note-openlibrary_enabled'
                        : 'openlibrary-help'
                    }
                    onChange={(e) => setOpenLibraryEnabled(e.target.checked)}
                    className="rounded-sm bg-zinc-950 border-zinc-700 text-blue-500 focus:ring-0 disabled:cursor-not-allowed"
                  />
                  <span>Enable OpenLibrary metadata provider</span>
                </label>
                <p id="openlibrary-help" className="text-xs text-zinc-400">
                  No API key required. Uses the public OpenLibrary API for book discovery and author lookups.
                </p>
                <OverrideNote settingKey="openlibrary_enabled" />
              </div>
              {connectionControl('openlibrary', 'OpenLibrary')}
            </section>
            {(['google_books_api_key', 'hardcover_api_key'] as const).map(key => {
              const google = key === 'google_books_api_key';
              const label = google ? 'Google Books' : 'Hardcover';
              const helpId = `${key}-help`;
              return (
                <section key={key} aria-label={label} className="bg-zinc-900 border border-zinc-800 rounded-xl p-5 space-y-3">
                  <div className="flex items-center justify-between gap-2">
                    <h3 className="text-sm font-semibold text-zinc-100">{label}</h3>
                    <OverrideBadge settingKey={key} />
                  </div>
                  <div className="max-w-lg space-y-1.5">
                    <label htmlFor={key} className="block text-xs text-zinc-300">{label} API key{google ? ' (optional)' : ''}</label>
                    {renderApiKeyInput({
                      id: key,
                      settingKey: key,
                      label: `${label} API key`,
                      value: metadataKeys[key],
                      onChange: (next) => setMetadataKeys((prev) => ({ ...prev, [key]: next })),
                      placeholder: google ? 'Enter API key (optional)' : 'Enter API key',
                      ariaDescribedBy: helpId,
                    })}
                    <OverrideNote settingKey={key} />
                    <p id={helpId} className="text-xs text-zinc-400">
                      {google
                        ? 'An API key is optional. Without one, requests use public access.'
                        : 'Required for Hardcover metadata enrichment and series discovery.'}
                    </p>
                  </div>
                  {connectionControl(google ? 'google-books' : 'hardcover', label)}
                </section>
              );
            })}
          </section>

          {syncSuccess && (
            <div className="p-3 bg-emerald-950/60 border border-emerald-800 text-emerald-300 text-xs rounded-lg flex items-center gap-2">
              <CheckCircle2 className="w-4 h-4 text-emerald-400" />
              Indexers synchronized successfully with Prowlarr API.
            </div>
          )}

          {/* Indexers Table */}
          {indexers.length === 0 ? (
            <div className="py-16 text-center border border-dashed border-zinc-800 rounded-xl">
              <Globe className="w-8 h-8 text-zinc-600 mx-auto mb-2" />
              <div className="text-sm font-medium text-zinc-400">No indexers configured</div>
              <div className="text-xs text-zinc-500 mt-1">
                Synchronize with Prowlarr to automatically populate Torznab and Newznab indexers.
              </div>
            </div>
          ) : (
            <div className="bg-zinc-900 border border-zinc-800 rounded-xl overflow-hidden">
              <table className="w-full text-left text-xs border-collapse">
                <thead>
                  <tr className="border-b border-zinc-800 bg-zinc-950/50 text-zinc-400 font-medium">
                    <th className="py-3 px-4">Indexer Name</th>
                    <th className="py-3 px-4">Protocol</th>
                    <th className="py-3 px-4">Priority</th>
                    <th className="py-3 px-4">Latency</th>
                    <th className="py-3 px-4">Last Sync</th>
                    <th className="py-3 px-4 text-right">Enabled</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-zinc-800/60">
                  {indexers.map((idx) => (
                    <tr key={idx.id} className="hover:bg-zinc-800/40 text-zinc-300">
                      <td className="py-3 px-4 font-semibold text-zinc-100 flex items-center gap-2">
                        <span
                          className={`w-2 h-2 rounded-full ${
                            idx.status === 'online'
                              ? 'bg-emerald-400'
                              : idx.status === 'degraded'
                              ? 'bg-amber-400'
                              : 'bg-rose-400'
                          }`}
                        />
                        {idx.name}
                      </td>
                      <td className="py-3 px-4 font-mono text-zinc-400">{idx.type}</td>
                      <td className="py-3 px-4 font-mono">{idx.priority}</td>
                      <td className="py-3 px-4 font-mono text-zinc-400">{idx.responseTimeMs}ms</td>
                      <td className="py-3 px-4 text-zinc-500">{idx.lastSync}</td>
                      <td className="py-3 px-4 text-right">
                        <input
                          type="checkbox"
                          checked={idx.enabled}
                          onChange={() => toggleIndexer(idx.id)}
                          className="rounded-sm bg-zinc-950 border-zinc-700 text-blue-500 focus:ring-0 cursor-pointer"
                        />
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      )}

      {/* TAB 3: LIBRARY & STORAGE */}
      {activeTab === 'library' && <HiddenLibraryReview onCatalogChanged={onCatalogChanged} />}
      {activeTab === 'library' && (
        <div className="bg-zinc-900 border border-zinc-800 rounded-xl p-6 space-y-5 max-w-2xl">
          <div>
            <h3 className="text-sm font-semibold text-zinc-100 flex items-center gap-2">
              <HardDrive className="w-4 h-4 text-amber-400" />
              Library Storage & Background Polling
            </h3>
            <p className="text-xs text-zinc-400 mt-0.5">
              Controls the root filesystem directory for imported books and background monitor intervals
            </p>
          </div>

          <div className="space-y-4 text-xs">
            <div>
              <label htmlFor="completed-download-root" className="block text-zinc-400 font-medium mb-1">Completed Download Directory</label>
              <input id="completed-download-root" type="text" value={librarySettings.completedDownloadRoot ?? ''}
                disabled={isOverridden('completed_download_root')}
                onChange={(e) => setLibrarySettings((prev) => ({ ...prev, completedDownloadRoot: e.target.value }))}
                className={inputClass(isOverridden('completed_download_root'))} aria-describedby="completed-download-help" />
              <p id="completed-download-help" className="mt-1.5 text-xs text-zinc-400">Configure your download clients in Prowlarr. Move finished downloads into this shared directory only after completion. Leave empty to disable ingestion.</p>
              <OverrideNote settingKey="completed_download_root" />
            </div>

            <div>
              <div className="flex items-center justify-between mb-1">
                <label htmlFor="library-root" className="block text-zinc-400 font-medium">
                  Library Root Directory
                </label>
                <OverrideBadge settingKey="library_root" />
              </div>
              <input
                id="library-root"
                type="text"
                value={librarySettings.rootPath}
                disabled={isOverridden('library_root')}
                onChange={(e) =>
                  setLibrarySettings((prev) => ({ ...prev, rootPath: e.target.value }))
                }
                className={inputClass(isOverridden('library_root'))}
              />
              <OverrideNote settingKey="library_root" />
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <div>
                <div className="flex items-center justify-between mb-1">
                  <label htmlFor="intake-root" className="block text-zinc-400 font-medium">Intake Directory</label>
                </div>
                <input
                  id="intake-root"
                  type="text"
                  value={librarySettings.intakeRoot ?? ''}
                  disabled={isOverridden('intake_root')}
                  onChange={(e) => setLibrarySettings((prev) => ({ ...prev, intakeRoot: e.target.value }))}
                  className={inputClass(isOverridden('intake_root'))}
                  aria-describedby={isOverridden('intake_root') ? 'intake-root-help override-note-intake_root' : 'intake-root-help'}
                />
                <p id="intake-root-help" className="mt-1.5 text-xs text-zinc-400">
                  Drop books here for automatic import. Imported files are removed from this directory. Leave empty to disable.
                </p>
                <OverrideNote settingKey="intake_root" />
              </div>
              <div>
                <div className="flex items-center justify-between mb-1">
                  <label htmlFor="intake-poll-interval" className="block text-zinc-400 font-medium">Intake Poll Interval</label>
                </div>
                <input
                  id="intake-poll-interval"
                  type="text"
                  value={librarySettings.intakePollInterval ?? '30s'}
                  disabled={isOverridden('intake_poll_interval')}
                  onChange={(e) => setLibrarySettings((prev) => ({ ...prev, intakePollInterval: e.target.value }))}
                  className={inputClass(isOverridden('intake_poll_interval'))}
                  aria-describedby={isOverridden('intake_poll_interval') ? 'intake-interval-help override-note-intake_poll_interval' : 'intake-interval-help'}
                />
                <p id="intake-interval-help" className="mt-1.5 text-xs text-zinc-400">Time between scans, such as 30s or 5m.</p>
                <OverrideNote settingKey="intake_poll_interval" />
              </div>
            </div>

            <div>
              <div className="flex items-center justify-between mb-1">
                <label htmlFor="staging-poll-interval" className="block text-zinc-400 font-medium">
                  Staging Poll Interval
                </label>
                <OverrideBadge settingKey="staging_poll_interval" />
              </div>
              <input
                id="staging-poll-interval"
                type="text"
                value={librarySettings.stagingPollInterval}
                disabled={isOverridden('staging_poll_interval')}
                onChange={(e) =>
                  setLibrarySettings((prev) => ({ ...prev, stagingPollInterval: e.target.value }))
                }
                className={inputClass(isOverridden('staging_poll_interval'))}
              />
              <OverrideNote settingKey="staging_poll_interval" />
            </div>

            <div>
              <label htmlFor="default-search-format" className="block text-zinc-400 font-medium mb-1">
                Default Search/Add Format
              </label>
              <select
                id="default-search-format"
                value={defaultSearchFormat}
                disabled={searchFormatLocked}
                aria-describedby={searchFormatLocked ? 'override-note-default_search_format' : undefined}
                onChange={(e) => setDefaultSearchFormat(e.target.value as RequestType)}
                className={inputClass(searchFormatLocked)}
              >
                <option value="ebook">eBook</option>
                <option value="audiobook">Audiobook</option>
                <option value="both">Both</option>
              </select>
              <OverrideNote settingKey="default_search_format" />
            </div>

            <div className="pt-3 border-t border-zinc-800/80">
              <div className="flex items-center justify-between gap-2">
                <label
                  htmlFor="bundle-series-in-library"
                  className={`flex items-center gap-2.5 text-zinc-200 font-medium ${
                    isOverridden('bundle_series_in_library') ? 'opacity-60 cursor-not-allowed' : 'cursor-pointer'
                  }`}
                >
                  <input
                    id="bundle-series-in-library"
                    type="checkbox"
                    checked={librarySettings.bundleSeriesInLibrary ?? true}
                    disabled={isOverridden('bundle_series_in_library')}
                    aria-describedby={
                      isOverridden('bundle_series_in_library')
                        ? 'bundle-series-help override-note-bundle_series_in_library'
                        : 'bundle-series-help'
                    }
                    onChange={(e) =>
                      setLibrarySettings((prev) => ({
                        ...prev,
                        bundleSeriesInLibrary: e.target.checked,
                      }))
                    }
                    className="rounded-sm bg-zinc-950 border-zinc-700 text-blue-500 focus:ring-0 disabled:cursor-not-allowed"
                  />
                  <span>Bundle series in Library view</span>
                </label>
                <OverrideBadge settingKey="bundle_series_in_library" />
              </div>
              <p id="bundle-series-help" className="mt-1.5 text-xs text-zinc-400">
                Group books belonging to the same series into a single series entry in the main Library view. Standalone books remain individual.
              </p>
              <OverrideNote settingKey="bundle_series_in_library" />
            </div>
          </div>
        </div>
      )}

      {/* TAB 4: QUALITY PROFILES */}
      {activeTab === 'quality' && (
        <div className="bg-zinc-900 border border-zinc-800 rounded-xl p-6 space-y-6 max-w-2xl">
          <div>
            <h3 className="text-sm font-semibold text-zinc-100 flex items-center gap-2">
              <Sliders className="w-4 h-4 text-purple-400" />
              Standard Library Quality Profile
            </h3>
            <p className="text-xs text-zinc-400 mt-0.5">
              Defines codec targets, file size limits, and accepted formats when evaluating and converting releases
            </p>
          </div>

          <div className="space-y-4 text-xs">
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <div>
                <div className="flex items-center justify-between mb-1">
                  <label htmlFor="allowed-languages" className="block text-zinc-400 font-medium">
                    Allowed Languages (comma-separated)
                  </label>
                  <OverrideBadge settingKey="allowed_languages" />
                </div>
                <input
                  id="allowed-languages"
                  type="text"
                  value={languagesInput}
                  disabled={isOverridden('allowed_languages')}
                  onChange={(e) => setLanguagesInput(e.target.value)}
                  className={inputClass(isOverridden('allowed_languages'))}
                />
                <OverrideNote settingKey="allowed_languages" />
              </div>
            </div>

            <div className="space-y-3">
              <label className="flex items-center gap-3 text-zinc-300">
                <input type="checkbox" checked={qualityProfile.convertEbooks ?? false}
                  disabled={isOverridden('convert_ebooks')}
                  onChange={(e) => setQualityProfile((prev) => ({ ...prev, convertEbooks: e.target.checked }))} />
                Automatically convert eBooks to target format
              </label>
              <OverrideNote settingKey="convert_ebooks" />
              <label htmlFor="ebook-target-format" className="block text-zinc-400 font-medium">Target eBook format</label>
              <select id="ebook-target-format" value={qualityProfile.ebookTargetFormat ?? 'EPUB'}
                disabled={!qualityProfile.convertEbooks || isOverridden('ebook_target_format')}
                className={inputClass(!qualityProfile.convertEbooks || isOverridden('ebook_target_format'))}
                onChange={(e) => setQualityProfile((prev) => ({ ...prev, ebookTargetFormat: e.target.value as 'EPUB' | 'AZW3' }))}>
                <option value="EPUB">EPUB</option><option value="AZW3">AZW3</option>
              </select>
              <OverrideNote settingKey="ebook_target_format" />
              <p className="text-zinc-400">Convert after downloading, before adding to the library.</p>
            </div>
            <div>
              <div className="flex items-center justify-between mb-1.5">
                <span className="block text-zinc-400 font-medium">Allowed eBook Formats</span>
                <OverrideBadge settingKey="allowed_formats" />
              </div>
              <p className="text-zinc-400 mb-3">Enable eBook formats to allow downloads. Move formats up to prefer them; disabled eBook formats are never acquired.</p>
              <OverrideBadge settingKey="ebook_format_preferences" />
              <ol aria-label="eBook format priority" className="space-y-2 max-w-lg">
                {[...enabledEbookFormats, ...disabledEbookFormats].map((fmt, index) => {
                  const isChecked = index < enabledEbookFormats.length;
                  return (
                    <li key={fmt} className="flex items-center gap-3 rounded-md border border-zinc-800 px-3 py-2">
                      <span className="w-6 text-zinc-400 tabular-nums">{isChecked ? index + 1 : ''}</span>
                      <span id={`ebook-format-${fmt}`} className="flex-1 text-zinc-200">{fmt}</span>
                      <button
                        type="button"
                        role="switch"
                        aria-checked={isChecked}
                        aria-labelledby={`ebook-format-${fmt}`}
                        aria-describedby={allowedFormatsLocked ? 'override-note-allowed_formats' : undefined}
                        disabled={allowedFormatsLocked}
                        onClick={() => toggleEbookFormat(fmt, isChecked)}
                        className={`inline-flex h-6 w-11 shrink-0 items-center rounded-full p-1 motion-safe:transition-colors
                          focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-blue-400 disabled:opacity-60
                          ${isChecked ? 'bg-blue-600 enabled:hover:bg-blue-500' : 'bg-zinc-600 enabled:hover:bg-zinc-500'}`}
                      >
                        <span aria-hidden="true" className={`size-4 rounded-full bg-white motion-safe:transition-transform ${isChecked ? 'translate-x-5' : 'translate-x-0'}`} />
                      </button>
                      <button type="button" aria-label={`Move ${fmt} up`}
                        disabled={formatPrioritiesLocked || !isChecked || index === 0}
                        onClick={() => moveEbookFormat(index, -1)} className="p-2 rounded-sm enabled:hover:bg-zinc-800 focus-visible:outline focus-visible:outline-2 focus-visible:outline-blue-400 disabled:opacity-40">
                        <ArrowUp size={16} aria-hidden="true" />
                      </button>
                      <button type="button" aria-label={`Move ${fmt} down`}
                        disabled={formatPrioritiesLocked || !isChecked || index === enabledEbookFormats.length - 1}
                        onClick={() => moveEbookFormat(index, 1)} className="p-2 rounded-sm enabled:hover:bg-zinc-800 focus-visible:outline focus-visible:outline-2 focus-visible:outline-blue-400 disabled:opacity-40">
                        <ArrowDown size={16} aria-hidden="true" />
                      </button>
                    </li>
                  );
                })}
              </ol>
              <OverrideNote settingKey="ebook_format_preferences" />
              <OverrideNote settingKey="allowed_formats" />
            </div>

            <div className="max-w-sm">
              <div>
                <div className="flex items-center justify-between mb-1">
                  <label htmlFor="max-audiobook-size-mb" className="block text-zinc-400 font-medium">
                    Max Audiobook Size (MB)
                  </label>
                  <OverrideBadge settingKey="max_audiobook_size_mb" />
                </div>
                <input
                  id="max-audiobook-size-mb"
                  type="number"
                  min={0}
                  step={1}
                  aria-describedby="max-audiobook-size-help"
                  value={qualityProfile.maxAudiobookSizeMb}
                  disabled={isOverridden('max_audiobook_size_mb')}
                  onChange={(e) =>
                    setQualityProfile((prev) => ({
                      ...prev,
                      maxAudiobookSizeMb: Number(e.target.value),
                    }))
                  }
                  className={inputClass(isOverridden('max_audiobook_size_mb'))}
                />
                <p id="max-audiobook-size-help" className="mt-1.5 text-xs text-zinc-400">
                  Applies only to audiobook downloads. 0 disables the audiobook limit; 1 MB = 1,048,576 bytes.
                </p>
                <OverrideNote settingKey="max_audiobook_size_mb" />
              </div>
            </div>

            <div className="max-w-sm">
              <div className="flex items-center justify-between mb-1">
                <label htmlFor="max-ebook-size-mb" className="block text-zinc-400 font-medium">
                  Maximum eBook File Size (MB)
                </label>
                <OverrideBadge settingKey="max_ebook_size_mb" />
              </div>
              <input
                id="max-ebook-size-mb"
                type="number"
                min={0}
                step={1}
                value={qualityProfile.maxEbookSizeBytes / (1024 * 1024)}
                disabled={isOverridden('max_ebook_size_mb')}
                aria-describedby="max-ebook-size-help"
                onChange={(e) => setQualityProfile((prev) => ({
                  ...prev,
                  maxEbookSizeBytes: Number(e.target.value) * 1024 * 1024,
                }))}
                className={inputClass(isOverridden('max_ebook_size_mb'))}
              />
              <p id="max-ebook-size-help" className="mt-1.5 text-xs text-zinc-400">
                Reject oversized eBook downloads such as large scans and omnibus archives. This limit applies only to eBooks. 0 disables the eBook limit; 1 MB = 1,048,576 bytes.
              </p>
              <OverrideNote settingKey="max_ebook_size_mb" />
            </div>

            <p className="text-zinc-400">Audiobooks always prefer M4B. MP3 downloads are automatically converted to M4B.</p>
          </div>
        </div>
      )}
    </div>
  );
};
