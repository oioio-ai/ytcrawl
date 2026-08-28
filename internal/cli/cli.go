// Package cli implements the ytcrawl command surface, including the
// crawlkit control contract (`metadata --json`) that crawlctl discovers.
package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/oioio-ai/ytcrawl/internal/cfg"
	"github.com/oioio-ai/ytcrawl/internal/pipeline"
	"github.com/oioio-ai/ytcrawl/internal/state"
	"github.com/oioio-ai/ytcrawl/internal/yt"
	"github.com/openclaw/crawlkit/config"
	"github.com/openclaw/crawlkit/control"
)

// Version is the ytcrawl release version.
const Version = "0.1.0"

const usage = `ytcrawl — local-first YouTube transcript archive crawler

Usage:
  ytcrawl init                          write config and create runtime dirs
  ytcrawl queue <url>...                enqueue video(s)/channel(s) for the next sync
  ytcrawl channels add|list|remove ...  manage channel subscriptions
  ytcrawl sync [--max-per-run N] [--no-qmd] [--no-jitter]
                                        run the ingest pipeline (idempotent)
  ytcrawl status [--json]               archive inventory and freshness
  ytcrawl runs [--limit N] [--json]     recent sync run history
  ytcrawl doctor [--json]               environment self-check
  ytcrawl metadata --json               crawlkit control manifest (for crawlctl)
  ytcrawl version                       print version

Global flags:
  --config <path>   override config file path
  --json            machine-readable output
`

// Main is the CLI entry point; returns the process exit code.
func Main(args []string) int {
	jsonMode := false
	var configPath string
	var rest []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			jsonMode = true
		case "--config":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "--config requires a path")
				return 2
			}
			i++
			configPath = args[i]
		default:
			rest = append(rest, args[i])
		}
	}
	if len(rest) == 0 {
		fmt.Print(usage)
		return 0
	}

	ctx := context.Background()
	cmd, cmdArgs := rest[0], rest[1:]
	switch cmd {
	case "version":
		fmt.Println("ytcrawl " + Version)
		return 0
	case "help", "--help", "-h":
		fmt.Print(usage)
		return 0
	}

	env, err := cfg.Load(configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ytcrawl: load config: %v\n", err)
		return 1
	}
	switch cmd {
	case "metadata":
		return cmdMetadata(env)
	case "init":
		return cmdInit(env, jsonMode)
	case "queue":
		return cmdQueue(ctx, env, jsonMode, cmdArgs)
	case "channels":
		return cmdChannels(ctx, env, cmdArgs)
	case "sync":
		return cmdSync(ctx, env, jsonMode, cmdArgs)
	case "status":
		return cmdStatus(ctx, env, jsonMode)
	case "runs":
		return cmdRuns(ctx, env, jsonMode, cmdArgs)
	case "doctor":
		return cmdDoctor(ctx, env, jsonMode)
	default:
		fmt.Fprintf(os.Stderr, "ytcrawl: unknown command %q\n\n%s", cmd, usage)
		return 2
	}
}

func cmdMetadata(env cfg.Env) int {
	manifest := buildManifest(env)
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return 1
	}
	fmt.Println(string(data))
	return 0
}

func buildManifest(env cfg.Env) control.Manifest {
	m := control.NewManifest("ytcrawl", "YouTube Crawl", "ytcrawl")
	m.Description = "Local-first YouTube transcript archive crawler producing OKF bundles."
	m.Paths = control.Paths{
		DefaultConfig:   env.ConfigPath,
		ConfigEnv:       env.App.ConfigEnv,
		DefaultDatabase: env.Paths.DBPath,
		DefaultCache:    env.Paths.CacheDir,
		DefaultLogs:     env.Paths.LogDir,
	}
	m.Commands = map[string]control.Command{
		"doctor": {Title: "Doctor", Argv: []string{"ytcrawl", "--json", "doctor"}, JSON: true},
		"status": {Title: "Status", Argv: []string{"ytcrawl", "--json", "status"}, JSON: true},
		"sync":   {Title: "Sync", Argv: []string{"ytcrawl", "--json", "sync"}, JSON: true, Mutates: true},
	}
	m.Capabilities = []string{"doctor", "status", "sync", "search"}
	m.Privacy = control.Privacy{
		ContainsPrivateMessages: false,
		LocalOnlyScopes:         []string{"youtube", "okf-bundle", "qmd"},
	}
	return m
}

func cmdInit(env cfg.Env, jsonMode bool) int {
	if err := env.EnsureDirs(); err != nil {
		fmt.Fprintf(os.Stderr, "ytcrawl: %v\n", err)
		return 1
	}
	if _, err := os.Stat(env.ConfigPath); err != nil {
		if err := writeConfig(env); err != nil {
			fmt.Fprintf(os.Stderr, "ytcrawl: write config: %v\n", err)
			return 1
		}
	}
	if err := touchArchive(env.ArchivePath()); err != nil {
		fmt.Fprintf(os.Stderr, "ytcrawl: %v\n", err)
		return 1
	}
	if jsonMode {
		data, _ := json.MarshalIndent(map[string]string{
			"config": env.ConfigPath, "database": env.Paths.DBPath,
			"bundle": env.File.BundleDir, "archive": env.ArchivePath(),
		}, "", "  ")
		fmt.Println(string(data))
		return 0
	}
	fmt.Printf("initialized ytcrawl\n  config:   %s\n  database: %s\n  bundle:   %s\n  archive:  %s\n",
		env.ConfigPath, env.Paths.DBPath, env.File.BundleDir, env.ArchivePath())
	fmt.Println("\nDiscoverable by crawlctl: add \"ytcrawl\" to your crawlctl controller config binaries list.")
	return 0
}

func cmdQueue(ctx context.Context, env cfg.Env, jsonMode bool, urls []string) int {
	if len(urls) == 0 {
		fmt.Fprintln(os.Stderr, "usage: ytcrawl queue <url>...")
		return 2
	}
	db, err := state.Open(ctx, env.Paths.DBPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ytcrawl: %v\n", err)
		return 1
	}
	defer db.Close()

	lines := []string{}
	for _, raw := range urls {
		kind, normalized := yt.ClassifyURL(raw)
		if kind == yt.KindUnknown {
			lines = append(lines, fmt.Sprintf("ignored (not a YouTube URL): %s", raw))
			continue
		}
		if err := db.Enqueue(ctx, string(kind), normalized); err != nil {
			fmt.Fprintf(os.Stderr, "ytcrawl: enqueue %s: %v\n", raw, err)
			return 1
		}
		label := "video"
		if kind == yt.KindChannel {
			label = "channel (subscribe + backfill)"
		}
		lines = append(lines, fmt.Sprintf("queued %s: %s", label, normalized))
	}
	if jsonMode {
		data, _ := json.MarshalIndent(map[string]any{"queued": len(lines)}, "", "  ")
		fmt.Println(string(data))
	} else {
		for _, l := range lines {
			fmt.Println(l)
		}
	}
	return 0
}

func cmdChannels(ctx context.Context, env cfg.Env, args []string) int {
	if len(args) == 0 {
		args = []string{"list"}
	}
	db, err := state.Open(ctx, env.Paths.DBPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ytcrawl: %v\n", err)
		return 1
	}
	defer db.Close()
	switch args[0] {
	case "add":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "usage: ytcrawl channels add <url>...")
			return 2
		}
		for _, raw := range args[1:] {
			kind, normalized := yt.ClassifyURL(raw)
			if kind != yt.KindChannel {
				fmt.Fprintf(os.Stderr, "ytcrawl: not a channel/playlist URL: %s\n", raw)
				return 1
			}
			if _, err := db.AddChannel(ctx, normalized); err != nil {
				fmt.Fprintf(os.Stderr, "ytcrawl: %v\n", err)
				return 1
			}
			_ = db.Enqueue(ctx, string(yt.KindChannel), normalized)
			fmt.Printf("subscribed: %s (backfill queued)\n", normalized)
		}
		return 0
	case "remove", "rm":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "usage: ytcrawl channels remove <url>")
			return 2
		}
		if err := db.RemoveChannel(ctx, args[1]); err != nil {
			fmt.Fprintf(os.Stderr, "ytcrawl: %v\n", err)
			return 1
		}
		fmt.Printf("unsubscribed: %s\n", args[1])
		return 0
	case "list":
		channels, err := db.Channels(ctx)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ytcrawl: %v\n", err)
			return 1
		}
		for _, c := range channels {
			fmt.Println(c)
		}
		return 0
	default:
		fmt.Fprintln(os.Stderr, "usage: ytcrawl channels add|list|remove ...")
		return 2
	}
}

func cmdSync(ctx context.Context, env cfg.Env, jsonMode bool, args []string) int {
	opts := pipeline.Options{Logf: func(f string, a ...any) {
		fmt.Fprintf(os.Stderr, "[ytcrawl "+time.Now().UTC().Format("15:04:05")+"] "+f+"\n", a...)
	}}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--max-per-run":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "--max-per-run requires a number")
				return 2
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n <= 0 {
				fmt.Fprintln(os.Stderr, "--max-per-run requires a positive integer")
				return 2
			}
			opts.MaxPerRun = n
		case "--no-qmd":
			opts.NoQMD = true
		case "--no-jitter":
			opts.NoJitter = true
		default:
			fmt.Fprintf(os.Stderr, "ytcrawl sync: unknown flag %q\n", args[i])
			return 2
		}
	}
	if os.Getenv("YTCRAWL_NO_JITTER") == "1" {
		opts.NoJitter = true
	}
	res, err := pipeline.Run(ctx, env, opts)
	if err == pipeline.ErrLocked {
		fmt.Fprintln(os.Stderr, "[ytcrawl] another sync holds the lock; exiting")
		return 0
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "ytcrawl: sync: %v\n", err)
		return 1
	}
	if jsonMode {
		data, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(data))
	} else {
		fmt.Printf("sync done: ingested %d, failed %d\n", res.Ingested, res.Failed)
	}
	return 0
}

func cmdStatus(ctx context.Context, env cfg.Env, jsonMode bool) int {
	db, err := state.Open(ctx, env.Paths.DBPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ytcrawl: %v\n", err)
		return 1
	}
	defer db.Close()

	channels, queue, err := db.Counts(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ytcrawl: %v\n", err)
		return 1
	}
	videos := countArchive(env.ArchivePath())
	docs := countDocs(env.File.BundleDir)
	last, _ := db.LastRun(ctx)

	summary := fmt.Sprintf("%d channels, %d videos archived, %d bundle docs, %d queued",
		channels, videos, docs, queue)
	st := control.NewStatus("ytcrawl", summary)
	st.ConfigPath = env.ConfigPath
	st.DatabasePath = env.Paths.DBPath
	st.Counts = []control.Count{
		control.NewCount("channels", "Channel subscriptions", int64(channels)),
		control.NewCount("videos", "Videos archived", int64(videos)),
		control.NewCount("bundle_docs", "OKF documents", int64(docs)),
		control.NewCount("queue", "Pending queue items", int64(queue)),
	}
	if last != nil {
		st.LastSyncAt = last.TS
		if ts, err := time.Parse(time.RFC3339, last.TS); err == nil {
			age := int64(time.Since(ts).Seconds())
			freshness := "stale"
			if age < int64(env.File.StaleAfterSec) {
				freshness = "fresh"
				st.State = "ok"
			} else {
				st.State = "stale"
			}
			st.Freshness = &control.Freshness{
				Status:            freshness,
				AgeSeconds:        age,
				StaleAfterSeconds: int64(env.File.StaleAfterSec),
			}
		}
		st.Summary += fmt.Sprintf("; last run %s (ingested %d, failed %d)", last.TS, last.Ingested, last.Failed)
	} else {
		st.State = "empty"
		st.Freshness = &control.Freshness{Status: "never", StaleAfterSeconds: int64(env.File.StaleAfterSec)}
	}

	if jsonMode {
		data, _ := json.MarshalIndent(st, "", "  ")
		fmt.Println(string(data))
		return 0
	}
	fmt.Println("ytcrawl", Version)
	fmt.Println("state:", st.State)
	fmt.Println("summary:", st.Summary)
	for _, c := range st.Counts {
		fmt.Printf("  %-22s %d\n", c.Label+":", c.Value)
	}
	if last != nil {
		fmt.Println("last run:", last.TS)
	}
	fmt.Println("config:", env.ConfigPath)
	fmt.Println("database:", env.Paths.DBPath)
	fmt.Println("bundle:", env.File.BundleDir)
	return 0
}

func cmdRuns(ctx context.Context, env cfg.Env, jsonMode bool, args []string) int {
	limit := 10
	for i := 0; i < len(args); i++ {
		if args[i] == "--limit" && i+1 < len(args) {
			i++
			if n, err := strconv.Atoi(args[i]); err == nil && n > 0 {
				limit = n
			}
		}
	}
	db, err := state.Open(ctx, env.Paths.DBPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ytcrawl: %v\n", err)
		return 1
	}
	defer db.Close()
	runs, err := db.RecentRuns(ctx, limit)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ytcrawl: %v\n", err)
		return 1
	}
	if jsonMode {
		data, _ := json.MarshalIndent(runs, "", "  ")
		fmt.Println(string(data))
		return 0
	}
	if len(runs) == 0 {
		fmt.Println("no runs recorded yet")
		return 0
	}
	for _, r := range runs {
		status := "ok"
		if !r.OK {
			status = "failed"
		}
		fmt.Printf("%s  %-6s ingested %-4d failed %d\n", r.TS, status, r.Ingested, r.Failed)
	}
	return 0
}

func cmdDoctor(ctx context.Context, env cfg.Env, jsonMode bool) int {
	type check struct {
		Name   string `json:"name"`
		Status string `json:"status"` // ok | warn | error
		Detail string `json:"detail,omitempty"`
	}
	var checks []check
	add := func(name, status, detail string) {
		checks = append(checks, check{Name: name, Status: status, Detail: detail})
	}

	if v, err := yt.Version(ctx); err == nil {
		add("yt-dlp", "ok", v)
	} else {
		add("yt-dlp", "error", "not found on PATH (brew install yt-dlp)")
	}
	if _, err := exec.LookPath("qmd"); err == nil {
		add("qmd", "ok", "local embedding search available")
	} else {
		add("qmd", "warn", "not installed; sync works, search embed skipped (npm i -g @tobilu/qmd)")
	}
	if _, err := os.Stat(env.ConfigPath); err == nil {
		add("config", "ok", env.ConfigPath)
	} else {
		add("config", "warn", "not initialized yet (run: ytcrawl init)")
	}
	if err := env.EnsureDirs(); err != nil {
		add("runtime-dirs", "error", err.Error())
	} else {
		add("runtime-dirs", "ok", env.Paths.BaseDir)
	}
	if err := touchArchive(env.ArchivePath()); err != nil {
		add("archive", "error", err.Error())
	} else {
		add("archive", "ok", env.ArchivePath())
	}
	db, err := state.Open(ctx, env.Paths.DBPath)
	if err != nil {
		add("database", "error", err.Error())
	} else {
		add("database", "ok", env.Paths.DBPath)
		db.Close()
	}
	if env.File.CookiesFrom != "" {
		add("cookies", "ok", "using --cookies-from-browser "+env.File.CookiesFrom)
	} else {
		add("cookies", "warn", "not configured; enable cookies_from_browser in config if YouTube bot-walls appear")
	}

	hasError := false
	for _, c := range checks {
		if c.Status == "error" {
			hasError = true
		}
	}
	if jsonMode {
		data, _ := json.MarshalIndent(map[string]any{"checks": checks, "ok": !hasError}, "", "  ")
		fmt.Println(string(data))
	} else {
		for _, c := range checks {
			marker := "✓"
			if c.Status != "ok" {
				marker = "!"
			}
			line := fmt.Sprintf("%s %-14s %s", marker, c.Name, c.Status)
			if c.Detail != "" {
				line += ": " + c.Detail
			}
			fmt.Println(line)
		}
	}
	if hasError {
		return 1
	}
	return 0
}

func touchArchive(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	return f.Close()
}

func writeConfig(env cfg.Env) error {
	return config.WriteTOML(env.ConfigPath, env.File, 0o644)
}

func countArchive(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n := 0
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "youtube ") {
			n++
		}
	}
	return n
}

func countDocs(bundleDir string) int {
	n := 0
	_ = filepath.Walk(bundleDir, func(_ string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().IsRegular() && strings.HasSuffix(info.Name(), ".md") {
			n++
		}
		return nil
	})
	return n
}