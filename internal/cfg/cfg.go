// Package cfg resolves ytcrawl configuration and paths on top of
// crawlkit/config (TOML loading, standard config paths, env overrides).
package cfg

import (
	"os"
	"path/filepath"

	"github.com/openclaw/crawlkit/config"
)

const AppName = "ytcrawl"

// File is the on-disk config.toml shape.
type File struct {
	Version       int    `toml:"version"`
	MaxPerRun     int    `toml:"max_per_run"`
	JitterSeconds int    `toml:"jitter_seconds"`
	MinSleepSec   int    `toml:"min_sleep_seconds"`
	MaxSleepSec   int    `toml:"max_sleep_seconds"`
	CookiesFrom   string `toml:"cookies_from_browser"`
	QMDCollection string `toml:"qmd_collection"`
	BundleDir     string `toml:"bundle_dir"`
	StaleAfterSec int    `toml:"stale_after_seconds"`
}

// Defaults returns the zero-risk config values (see okf-ingest spec v0.1).
func Defaults() File {
	return File{
		Version:       1,
		MaxPerRun:     15,
		JitterSeconds: 900,
		MinSleepSec:   15,
		MaxSleepSec:   45,
		QMDCollection: "youtube",
		StaleAfterSec: 8 * 3600, // sync cron is 6h; stale past 8h
	}
}

// Env is the fully resolved runtime environment.
type Env struct {
	App        config.App
	Paths      config.Paths
	ConfigPath string
	File       File
}

func applyDefaults(f *File) {
	d := Defaults()
	if f.Version == 0 {
		f.Version = d.Version
	}
	if f.MaxPerRun <= 0 {
		f.MaxPerRun = d.MaxPerRun
	}
	if f.JitterSeconds < 0 {
		f.JitterSeconds = d.JitterSeconds
	}
	if f.MinSleepSec <= 0 {
		f.MinSleepSec = d.MinSleepSec
	}
	if f.MaxSleepSec < f.MinSleepSec {
		f.MaxSleepSec = d.MaxSleepSec
	}
	if f.QMDCollection == "" {
		f.QMDCollection = d.QMDCollection
	}
	if f.StaleAfterSec <= 0 {
		f.StaleAfterSec = d.StaleAfterSec
	}
}

// Load resolves config path (flag > env > default), loads TOML if present,
// applies defaults, and ensures runtime directories exist.
func Load(flagPath string) (Env, error) {
	app := config.App{Name: AppName, PlatformDirs: true}
	paths, err := app.DefaultPaths()
	if err != nil {
		return Env{}, err
	}
	configPath, err := app.ResolveConfigPath(flagPath)
	if err != nil {
		return Env{}, err
	}
	if err := os.MkdirAll(paths.BaseDir, 0o755); err != nil {
		return Env{}, err
	}
	env := Env{App: app, Paths: paths, ConfigPath: configPath, File: Defaults()}
	if _, err := os.Stat(config.ExpandHome(configPath)); err == nil {
		if err := config.LoadTOML(configPath, &env.File); err != nil {
			return Env{}, err
		}
	}
	applyDefaults(&env.File)
	if env.File.BundleDir == "" {
		env.File.BundleDir = env.BundleDir()
	} else {
		env.File.BundleDir = config.ExpandHome(env.File.BundleDir)
	}
	return env, nil
}

// ArchivePath is the yt-dlp --download-archive file: THE dedupe store.
func (e Env) ArchivePath() string {
	return filepath.Join(e.Paths.BaseDir, "state", "youtube", "archive.txt")
}

// BundleDir is the OKF bundle root and QMD collection target.
func (e Env) BundleDir() string {
	return filepath.Join(e.Paths.BaseDir, "bundles", "youtube")
}

// LockPath guards concurrent syncs (flock).
func (e Env) LockPath() string {
	return filepath.Join(e.Paths.BaseDir, "sync.lock")
}

// EnsureDirs creates every directory ytcrawl writes into.
func (e Env) EnsureDirs() error {
	for _, dir := range []string{
		e.Paths.BaseDir,
		e.Paths.CacheDir,
		e.Paths.LogDir,
		filepath.Dir(e.ArchivePath()),
		e.File.BundleDir,
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return nil
}
