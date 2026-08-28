# ytcrawl Spec

This file is the build contract for contributors working in this repo.

Goal:

- local-first YouTube transcript crawler in the `openclaw` crawl-app family
- durable, idempotent ingestion into [Open Knowledge Format](https://github.com/GoogleCloudPlatform/open-knowledge-format) bundles
- queryable locally via [QMD](https://github.com/tobi/qmd) (on-device GGUF embeddings)
- discoverable by [`crawlctl`](https://github.com/openclaw/crawlkit) via the crawlkit control contract
- never ingest the same video twice; keep subscribed channels current forever

## Lineage

ytcrawl is the Go/crawlkit successor of the `okf-ingest` skill prototype
(bash + python + JSONL state). The architecture is unchanged:

```
agent (router) ──▶ ytcrawl queue <url> ──▶ SQLite queue
                                              │
crawlctl / cron / manual ──▶ ytcrawl sync
                              │
      yt-dlp transcripts ──▶ OKF markdown bundle ──▶ qmd embed
```

**Principle: state lives in SQLite + the yt-dlp archive file, logic lives in
the binary, the agent is a stateless router.** Any component can die without
losing work.

## Requirements Already Chosen

- language: Go 1.26.6+
- shared mechanics: `github.com/openclaw/crawlkit` (`config`, `store`, `control`)
- config: TOML at platform-native paths —
  macOS `~/Library/Application Support/ytcrawl/config.toml`,
  Linux `${XDG_CONFIG_HOME:-~/.config}/ytcrawl/config.toml`
  (env override `YTCRAWL_CONFIG`; legacy `~/.config/ytcrawl` still loads)
- state: SQLite in the platform data dir (channels, queue, runs)
- dedupe: yt-dlp `--download-archive` in the data dir's
  `state/youtube/archive.txt` (THE dedupe store; a video is marked only
  after full success)
- bundle: OKF markdown at `~/.config/ytcrawl/bundles/youtube/`
- search: QMD collection `youtube` (local GGUF embeddings, no cloud)
- provider surface: yt-dlp only; no YouTube API, no API keys

## Control contract (crawlctl discovery)

`ytcrawl metadata --json` emits `crawlkit.control.v1`:

- id: `ytcrawl`
- commands: `doctor`, `status`, `sync` (sync is `mutates`)
- privacy: `contains_private_messages: false`, local-only scopes
  `youtube`, `okf-bundle`, `qmd`

The manifest `sync` command is the default crawlctl refresh job. Until
`ytcrawl` is added to crawlkit's `DefaultBinaries()`, users add `"ytcrawl"`
to their crawlctl controller config binaries list.

## CLI contract

| Command | Purpose |
| --- | --- |
| `init` | write config.toml, create runtime dirs, touch archive |
| `queue <url>...` | classify and enqueue video(s) / channel(s) |
| `channels add\|list\|remove` | manage subscriptions |
| `sync` | full pipeline; idempotent; flock-protected |
| `status [--json]` | inventory + freshness (crawlkit `control.Status`) |
| `runs [--limit N] [--json]` | recent sync run history |
| `doctor [--json]` | environment self-check |
| `metadata --json` | crawlkit manifest |

`sync` flags: `--max-per-run N` (backfill governor), `--no-qmd`,
`--no-jitter`. Env `YTCRAWL_NO_JITTER=1` disables jitter globally.

## Sync algorithm (idempotent stages)

1. **flock** on `sync.lock`; a second run exits 0 immediately.
2. **Jitter** (default 0–900s) unless disabled.
3. **Drain queue:** videos → ingest; channels → subscribe + refresh.
   Failed rows keep `last_error` and retry next run; successes are deleted.
4. **Channel refresh:** `yt-dlp --flat-playlist --print id <url>` per
   subscription; new IDs = candidates minus `archive.txt`.
5. **Ingest** each new video (capped `max_per_run` per channel, default 15):
   `yt-dlp --skip-download --write-info-json --write-subs --write-auto-subs
   --sub-langs "en.*" --convert-subs srt --download-archive ...` plus
   throttle flags (`--sleep-requests`, `--min/max-sleep-interval`,
   `--sleep-subtitles`, `--limit-rate`, retries).
   Random 15–45s pause between videos in Go.
6. **Transform → OKF:** VTT/SRT → plain text (drop cues/tags/rolling dupes);
   write `bundles/<channel_id>/videos/<id>.md` with frontmatter
   (type, id, channel, title, url, published, duration_sec, generated,
   status, sources). A transform failure unmarks the archive line so the
   whole video retries.
7. **Re-index:** regenerate `index.md` at bundle and channel levels.
8. **QMD sync:** `qmd collection add <bundle> --name youtube` + `qmd embed`
   (incremental, on-device). Skipped with `--no-qmd` or when qmd is absent.
9. **Record run** (ts, ok, ingested, failed).

## Config reference

```toml
version = 1
max_per_run = 15                # videos per channel per sync run
jitter_seconds = 900            # random start delay for scheduled runs
min_sleep_seconds = 15          # pause between video ingests
max_sleep_seconds = 45
cookies_from_browser = ""       # e.g. "safari" if YouTube bot-walls
qmd_collection = "youtube"
bundle_dir = ""                 # override the default bundle path
stale_after_seconds = 28800     # status freshness threshold
```

## Go package layout

```text
cmd/ytcrawl/          entry point
internal/cli/         command surface + control manifest
internal/cfg/         config + paths (crawlkit/config)
internal/state/       SQLite queue/channels/runs (crawlkit/store)
internal/yt/          yt-dlp wrapper (provider-owned, stays here)
internal/okf/         subtitle cleaning, OKF docs, index generation
internal/pipeline/    sync orchestration (flock, jitter, stages)
```

## Compatibility gates

- Never touch the SQLite schema in a breaking way without a migration note.
- The `archive.txt` line format (`youtube <id>`) is yt-dlp's contract; never rewrite it.
- `metadata --json` output must keep parsing as `crawlkit.control.v1`.
- Tests use temp dirs only; never a real user archive.