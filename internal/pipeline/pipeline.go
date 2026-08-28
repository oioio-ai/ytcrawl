// Package pipeline orchestrates the idempotent sync stages: queue drain,
// channel refresh, throttled ingest, OKF transform, index rebuild, QMD sync.
// Concurrent runs are impossible (flock); per-video failures are isolated.
package pipeline

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/oioio-ai/ytcrawl/internal/cfg"
	"github.com/oioio-ai/ytcrawl/internal/okf"
	"github.com/oioio-ai/ytcrawl/internal/state"
	"github.com/oioio-ai/ytcrawl/internal/yt"
)

// ErrLocked is returned when another sync already holds the run lock.
var ErrLocked = fmt.Errorf("another ytcrawl sync holds the lock")

// Options tunes a single sync run.
type Options struct {
	MaxPerRun int    // backfill governor: max videos per channel per run
	NoQMD     bool   // skip the qmd collection/embed step
	NoJitter  bool   // skip the randomized start delay
	Cookies   string // optional --cookies-from-browser value
	Logf      func(format string, args ...any)
}

// Result summarizes one sync run.
type Result struct {
	Ingested int
	Failed   int
	Errors   []string
}

// Run executes the full pipeline. It returns ErrLocked if another run is
// active, and a nil error even when individual videos failed (they stay
// queued/unarchived and retry next run).
func Run(ctx context.Context, env cfg.Env, opts Options) (*Result, error) {
	if opts.MaxPerRun <= 0 {
		opts.MaxPerRun = env.File.MaxPerRun
	}
	if opts.Cookies == "" {
		opts.Cookies = env.File.CookiesFrom
	}
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}

	lock, err := acquireLock(env.LockPath())
	if err != nil {
		return nil, err
	}
	defer lock.close()

	if err := env.EnsureDirs(); err != nil {
		return nil, err
	}
	if err := touch(env.ArchivePath()); err != nil {
		return nil, err
	}

	// Jittered start keeps scheduled runs human-shaped.
	if !opts.NoJitter && env.File.JitterSeconds > 0 {
		delay := time.Duration(rand.Intn(env.File.JitterSeconds)) * time.Second
		opts.Logf("jitter: sleeping %s", delay.Round(time.Second))
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	db, err := state.Open(ctx, env.Paths.DBPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	res := &Result{}
	p := &run{ctx: ctx, env: env, opts: opts, db: db, res: res, perChan: map[string]int{}}

	p.drainQueue()
	p.refreshAllChannels()
	p.reindex()
	p.qmdSync()

	ok := res.Failed == 0
	if err := db.RecordRun(ctx, ok, res.Ingested, res.Failed); err != nil {
		opts.Logf("WARN: record run: %v", err)
	}
	return res, nil
}

type run struct {
	ctx     context.Context
	env     cfg.Env
	opts    Options
	db      *state.DB
	res     *Result
	perChan map[string]int
}

func (r *run) logf(format string, args ...any) {
	r.opts.Logf(format, args...)
}

// drainQueue processes pending queue items (videos and new channels).
func (r *run) drainQueue() {
	items, err := r.db.Pending(r.ctx)
	if err != nil {
		r.fail("queue read: %v", err)
		return
	}
	for _, item := range items {
		switch yt.Kind(item.Kind) {
		case yt.KindVideo:
			if err := r.ingest(item.URL); err != nil {
				r.fail("video %s: %v", item.URL, err)
				_ = r.db.FailQueue(r.ctx, item.ID, err.Error())
				continue
			}
			r.res.Ingested++
			_ = r.db.ResolveQueue(r.ctx, item.ID)
		case yt.KindChannel:
			if _, err := r.db.AddChannel(r.ctx, item.URL); err != nil {
				r.fail("channel %s: %v", item.URL, err)
				_ = r.db.FailQueue(r.ctx, item.ID, err.Error())
				continue
			}
			r.refreshChannel(item.URL)
			_ = r.db.ResolveQueue(r.ctx, item.ID)
		default:
			_ = r.db.FailQueue(r.ctx, item.ID, "unrecognized URL")
		}
	}
}

// refreshAllChannels catches every subscription up with new uploads.
func (r *run) refreshAllChannels() {
	channels, err := r.db.Channels(r.ctx)
	if err != nil {
		r.fail("channels read: %v", err)
		return
	}
	for _, url := range channels {
		r.refreshChannel(url)
	}
}

// refreshChannel ingests new videos for one channel under the backfill cap.
func (r *run) refreshChannel(channelURL string) {
	ids, err := yt.ChannelVideoIDs(r.ctx, channelURL)
	if err != nil {
		r.logf("WARN: %v", err)
		return
	}
	if len(ids) == 0 {
		r.logf("WARN: no videos listed for %s", channelURL)
		return
	}
	ingested := 0
	for _, id := range ids {
		if archived(r.env.ArchivePath(), id) {
			continue
		}
		if r.perChan[channelURL] >= r.opts.MaxPerRun {
			r.logf("cap (%d) reached for %s; rest next run", r.opts.MaxPerRun, channelURL)
			return
		}
		videoURL := "https://www.youtube.com/watch?v=" + id
		if err := r.ingest(videoURL); err != nil {
			r.fail("video %s: %v", videoURL, err)
			continue
		}
		r.res.Ingested++
		ingested++
		r.perChan[channelURL]++
		r.sleepBetweenVideos()
	}
	if ingested > 0 {
		r.logf("%s: ingested %d new", channelURL, ingested)
	}
}

// ingest downloads + transforms one video. A transform failure unmarks the
// archive so the next run retries the whole video.
func (r *run) ingest(videoURL string) error {
	r.logf("ingest: %s", videoURL)
	tmp, err := os.MkdirTemp("", "ytcrawl-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	infoPath, err := yt.Ingest(r.ctx, videoURL, r.env.ArchivePath(), tmp, r.opts.Cookies)
	if err != nil {
		return err
	}
	docPath, err := okf.BuildVideoDoc(infoPath, r.env.File.BundleDir, time.Now())
	if err != nil {
		if id, idErr := yt.VideoIDFromInfo(infoPath); idErr == nil && id != "" {
			_ = yt.UnmarkArchive(r.env.ArchivePath(), id)
		}
		return fmt.Errorf("to_okf: %w", err)
	}
	// Mark only after full success: yt-dlp never writes the archive line
	// under --skip-download, so the pipeline owns the dedupe record.
	if id, idErr := yt.VideoIDFromInfo(infoPath); idErr == nil && id != "" {
		if err := yt.MarkArchive(r.env.ArchivePath(), id); err != nil {
			r.logf("WARN: archive mark failed for %s: %v", id, err)
		}
	} else {
		r.logf("WARN: could not read video id from %s; not marked", filepath.Base(infoPath))
	}
	r.logf("ok: %s", docPath)
	return nil
}

func (r *run) sleepBetweenVideos() {
	lo, hi := r.env.File.MinSleepSec, r.env.File.MaxSleepSec
	if hi < lo {
		hi = lo
	}
	delay := time.Duration(lo+rand.Intn(hi-lo+1)) * time.Second
	select {
	case <-time.After(delay):
	case <-r.ctx.Done():
	}
}

// reindex regenerates OKF index.md files.
func (r *run) reindex() {
	if err := okf.RegenerateIndexes(r.env.File.BundleDir, time.Now()); err != nil {
		r.logf("WARN: index generation failed: %v", err)
	}
}

// qmdSync registers the bundle as a QMD collection and embeds incrementally.
func (r *run) qmdSync() {
	if r.opts.NoQMD {
		return
	}
	if _, err := yt.Version(r.ctx); err != nil {
		// yt-dlp missing would have failed every ingest already; only warn here.
		r.logf("WARN: yt-dlp unavailable: %v", err)
	}
	if _, err := execLookPath("qmd"); err != nil {
		r.logf("WARN: qmd not installed; skipping embed (npm i -g @tobilu/qmd)")
		return
	}
	if err := runStep(r.ctx, "qmd", "collection", "add", r.env.File.BundleDir, "--name", r.env.File.QMDCollection); err != nil {
		// Idempotent: an existing collection with the same name is fine.
		if !strings.Contains(err.Error(), "already exists") {
			r.fail("qmd collection add: %v", err)
			return
		}
	}
	// Rescan first: embed only covers docs already in the collection index,
	// so without `update` newly ingested videos stay invisible to search.
	if err := runStep(r.ctx, "qmd", "update"); err != nil {
		r.fail("qmd update: %v", err)
		return
	}
	if err := runStep(r.ctx, "qmd", "embed"); err != nil {
		r.fail("qmd embed: %v", err)
	}
}

func (r *run) fail(format string, args ...any) {
	r.res.Failed++
	msg := fmt.Sprintf(format, args...)
	r.res.Errors = append(r.res.Errors, msg)
	r.logf("FAIL: %s", msg)
}

// --- helpers -------------------------------------------------------------

func acquireLock(path string) (*fileLock, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, ErrLocked
	}
	return &fileLock{f: f}, nil
}

type fileLock struct{ f *os.File }

func (l *fileLock) close() {
	_ = syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
	_ = l.f.Close()
}

func touch(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	return f.Close()
}

// archived checks the yt-dlp download-archive for one video ID.
func archived(archivePath, id string) bool {
	data, err := os.ReadFile(archivePath)
	if err != nil {
		return false
	}
	line := "youtube " + id
	for _, l := range strings.Split(string(data), "\n") {
		if l == line {
			return true
		}
	}
	return false
}
