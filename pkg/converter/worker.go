package converter

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/t0ggl/callimachus/pkg/catalog"
	"github.com/t0ggl/callimachus/pkg/database"
)

// WorkerConfig holds configuration options for the converter worker instance.
type WorkerConfig struct {
	WorkerID      string
	PollInterval  time.Duration
	SampleRate    int
	Channels      int
	WorkDir       string
	OnStageChange func(stage string, percent float64)
}

// Worker executes single-job converter processing pipelines.
type Worker struct {
	queue  *Queue
	runner CommandRunner
	prober *Prober
	muxer  *Muxer
	cfg    WorkerConfig
}

// NewWorker initializes a new Worker instance.
func NewWorker(queue *Queue, runner CommandRunner, cfg WorkerConfig) *Worker {
	if runner == nil {
		runner = NewRealRunner()
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 1 * time.Second
	}
	if cfg.WorkDir == "" {
		cfg.WorkDir = filepath.Join(os.TempDir(), "callimachus-converter")
	}

	prober := NewProber(runner)
	muxer := NewMuxer(runner, MuxerConfig{
		SampleRate: cfg.SampleRate,
		Channels:   cfg.Channels,
		TempDir:    cfg.WorkDir,
	})

	return &Worker{
		queue:  queue,
		runner: runner,
		prober: prober,
		muxer:  muxer,
		cfg:    cfg,
	}
}

// Run starts the continuous worker loop, leasing and processing one job at a time
// until ctx is cancelled.
func (w *Worker) Run(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		processed, _ := w.RunOnce(ctx)

		if !processed {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(w.cfg.PollInterval):
			}
		}
	}
}

// RunOnce attempts to lease and process strictly one pending conversion job.
// Returns true if a job was leased and processed, false if no pending jobs were available.
func (w *Worker) RunOnce(ctx context.Context) (bool, error) {
	job, err := w.queue.LeaseJob(ctx, w.cfg.WorkerID)
	if err != nil {
		if ctx.Err() == nil {
			slog.ErrorContext(ctx, "conversion worker could not lease job")
		}
		return false, fmt.Errorf("lease job failed: %w", err)
	}
	if job == nil {
		return false, nil
	}

	slog.InfoContext(ctx, "conversion job started", "job_id", job.ID, "attempt", job.Attempts)
	jobCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			var cancelled bool
			err := w.queue.db.QueryRowContext(jobCtx, "SELECT status='cancelled' FROM conversion_queue WHERE id=?", job.ID).Scan(&cancelled)
			if cancelled || errors.Is(err, sql.ErrNoRows) {
				stop()
				return
			}
			select {
			case <-jobCtx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	err = w.ProcessJob(jobCtx, job)
	cancelled := jobCtx.Err() != nil && ctx.Err() == nil
	stop()
	<-done
	if cancelled {
		return true, nil
	}
	if err != nil {
		slog.WarnContext(ctx, "conversion job failed", "job_id", job.ID, "attempt", job.Attempts)
		// Persist the interrupted attempt even if the worker's context was cancelled.
		failureCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		failErr := w.queue.FailJob(failureCtx, job.ID, err)
		if errors.Is(failErr, ErrJobNotFound) {
			return true, nil
		}
		if failErr != nil {
			slog.ErrorContext(ctx, "conversion worker could not save job failure", "job_id", job.ID)
			return true, fmt.Errorf("job failed with: %v, queue fail update failed: %w", err, failErr)
		}
		return true, err
	}

	completeErr := w.queue.CompleteJob(ctx, job.ID)
	if completeErr != nil {
		slog.ErrorContext(ctx, "conversion worker could not mark job complete", "job_id", job.ID)
		return true, fmt.Errorf("complete job failed: %w", completeErr)
	}

	if w.cfg.OnStageChange != nil {
		w.cfg.OnStageChange(StageCompleted, 100.0)
	}
	slog.InfoContext(ctx, "conversion job completed", "job_id", job.ID)
	return true, nil
}

// ProcessJob executes the end-to-end conversion pipeline for a single leased job:
// 1. Probing audio files and ordering
// 2. Compiling FFMETADATA1 chapters
// 3. Converting / muxing to temporary .m4b
// 4. Tagging
// 5. Atomic move to canonical destination
func (w *Worker) ProcessJob(ctx context.Context, job *database.ConversionQueueItem) error {
	if job == nil {
		return errors.New("cannot process nil job")
	}

	var intake *intakeImport
	var payload string
	if err := w.queue.db.QueryRowContext(ctx, "SELECT intake_context FROM conversion_queue WHERE id=?", job.ID).Scan(&payload); err != nil {
		return err
	}
	sourcePath := job.SourcePath
	var intakeFiles []string
	if payload != "" {
		intake = new(intakeImport)
		if err := json.Unmarshal([]byte(payload), intake); err != nil {
			return err
		}
		if err := os.MkdirAll(w.cfg.WorkDir, 0755); err != nil {
			return err
		}
		dir, err := os.MkdirTemp(w.cfg.WorkDir, "intake-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		intakeFiles, err = intake.Source.Copy(ctx, dir)
		if err != nil {
			return err
		}
		if len(intakeFiles) == 0 {
			return errors.New("intake conversion has no source files")
		}
		sourcePath = intakeFiles[0]
	}

	if ext := strings.ToLower(filepath.Ext(job.TargetPath)); ext == ".epub" || ext == ".azw3" {
		return w.processEbook(ctx, job, sourcePath, intake)
	}

	w.reportStage(ctx, job.ID, StagePreparing, 10.0)

	audioFiles := intakeFiles
	if intake == nil {
		var err error
		audioFiles, err = ResolveAudioFiles(sourcePath)
		if err != nil {
			return fmt.Errorf("resolve audio files: %w", err)
		}
	}

	if len(audioFiles) == 0 {
		return errors.New("no audio files found in source path")
	}

	probes, err := w.prober.ProbeFiles(ctx, audioFiles)
	if err != nil {
		return fmt.Errorf("probe audio files: %w", err)
	}
	for _, p := range probes {
		if strings.EqualFold(filepath.Ext(p.FilePath), ".mp4") && p.HasVideoStream {
			return fmt.Errorf("source file %s contains a video stream and is not an audiobook", filepath.Base(p.FilePath))
		}
	}

	var totalDuration float64
	for _, p := range probes {
		totalDuration += p.Duration
	}
	totalDurationMs := totalDuration * 1000.0

	w.reportStage(ctx, job.ID, StagePreparing, 20.0)

	// Step 2: Encoding / Chapter preparation
	copyAudio := CanCopyAudioForM4B(w.muxer.cfg, probes)
	if !isM4BPassthrough(audioFiles) && !copyAudio {
		w.reportStage(ctx, job.ID, StageConverting, 25.0)
	}

	jobWorkDir := filepath.Join(w.cfg.WorkDir, fmt.Sprintf("job-%s", job.ID))
	if err := os.MkdirAll(jobWorkDir, 0755); err != nil {
		return fmt.Errorf("create job work dir: %w", err)
	}
	defer func() {
		_ = os.RemoveAll(jobWorkDir)
	}()

	if intake != nil {
		for i, probe := range probes {
			probe.FilePath = intake.Source.Files[i].Path
		}
	}
	chapters := ChaptersFromProbes(probes)
	if intake != nil {
		audioFiles, err = w.prepareIntakeTracks(ctx, jobWorkDir, audioFiles, probes)
		if err != nil {
			return err
		}
	}

	meta := AudioMetadata{}
	if len(probes) > 0 {
		meta.Title = probes[0].Title
		meta.Artist = probes[0].Artist
		meta.Album = probes[0].Album
		meta.Composer = probes[0].Composer
		meta.Date = probes[0].Date
	}
	if intake != nil {
		meta = intake.audioMetadata()
	}
	if meta.Title == "" {
		baseName := filepath.Base(job.TargetPath)
		meta.Title = strings.TrimSuffix(baseName, filepath.Ext(baseName))
	}

	metaPath := filepath.Join(jobWorkDir, "metadata.txt")
	if isM4BPassthrough(audioFiles) {
		// Keep the original chapter table and all existing tags during remuxing.
		metaPath = ""
	} else if err := WriteFFMetadataFile(metaPath, meta, chapters); err != nil {
		return fmt.Errorf("write ffmetadata file: %w", err)
	}

	coverImage := ""
	if intake == nil {
		coverImage = findCoverImage(job.SourcePath)
	} else if len(intake.Cover) > 0 {
		coverImage = filepath.Join(jobWorkDir, "cover.jpg")
		if err := os.WriteFile(coverImage, intake.Cover, 0600); err != nil {
			return err
		}
	}

	// Step 3: Muxing
	w.reportStage(ctx, job.ID, StageMuxing, 30.0)

	tempOutputFile := filepath.Join(jobWorkDir, "output.m4b")
	muxInput := MuxInput{
		AudioFiles:   audioFiles,
		MetadataFile: metaPath,
		CoverImage:   coverImage,
		OutputFile:   tempOutputFile,
		Metadata:     meta,
		CopyAudio:    copyAudio,
	}

	progressCb := func(pct float64) {
		// Scale progress from 30.0% to 85.0%
		scaledPct := 30.0 + (pct * 0.55)
		if scaledPct > 85.0 {
			scaledPct = 85.0
		}
		_ = w.queue.UpdateProgress(ctx, job.ID, StageMuxing, scaledPct, nil)
		if w.cfg.OnStageChange != nil {
			w.cfg.OnStageChange(StageMuxing, scaledPct)
		}
	}

	err = w.muxer.Mux(ctx, muxInput, totalDurationMs, progressCb)
	if err != nil {
		return fmt.Errorf("mux audio: %w", err)
	}

	// Step 4: Tagging
	w.reportStage(ctx, job.ID, StageTagging, 90.0)

	// Step 5: Moving atomically to canonical destination
	if err := w.reportStage(ctx, job.ID, StageMoving, 95.0); err != nil {
		return err
	}

	if intake != nil {
		return intake.publish(ctx, w.queue.db, tempOutputFile, nil)
	}

	targetDir := filepath.Dir(job.TargetPath)
	if err := os.MkdirAll(targetDir, 0755); err != nil {
		return fmt.Errorf("create target directory: %w", err)
	}

	var cover []byte
	if coverImage != "" {
		cover, err = os.ReadFile(coverImage)
		if err != nil {
			return err
		}
	}
	if err := catalog.New(w.queue.db).IngestConvertedAudio(ctx, job.EditionID, tempOutputFile, job.TargetPath, cover); err != nil {
		return fmt.Errorf("atomic move to target path: %w", err)
	}

	return nil
}

func (w *Worker) reportStage(ctx context.Context, jobID, stage string, percent float64) error {
	slog.DebugContext(ctx, "conversion job stage changed", "job_id", jobID, "stage", stage)
	if err := w.queue.UpdateProgress(ctx, jobID, stage, percent, nil); err != nil {
		return err
	}
	if w.cfg.OnStageChange != nil {
		w.cfg.OnStageChange(stage, percent)
	}
	return nil
}

func findCoverImage(sourcePath string) string {
	fi, err := os.Stat(sourcePath)
	if err != nil {
		return ""
	}

	var dir string
	if fi.IsDir() {
		dir = sourcePath
	} else {
		dir = filepath.Dir(sourcePath)
	}

	candidates := []string{
		"cover.jpg", "cover.jpeg", "cover.png",
		"folder.jpg", "folder.jpeg", "folder.png",
		"front.jpg", "front.jpeg", "front.png",
	}

	for _, c := range candidates {
		p := filepath.Join(dir, c)
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}

	// Also check case-insensitive match in directory
	var found string
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		name := strings.ToLower(d.Name())
		for _, c := range candidates {
			if name == c {
				found = path
				return filepath.SkipAll
			}
		}
		return nil
	})

	return found
}
