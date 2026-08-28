# ytcrawl 📼 — Pull YouTube down to earth

[![CI](https://img.shields.io/github/actions/workflow/status/oioio-ai/ytcrawl/ci.yml?branch=main&style=flat-square&label=ci)](https://github.com/oioio-ai/ytcrawl/actions/workflows/ci.yml)
[![License](https://img.shields.io/github/license/oioio-ai/ytcrawl?style=flat-square)](LICENSE)

Durable, idempotent ingestion of YouTube videos and channels into
[Open Knowledge Format](https://github.com/GoogleCloudPlatform/open-knowledge-format)
(OKF) bundles — queryable locally with [QMD](https://github.com/tobi/qmd).

Part of the `openclaw` crawl-app family (`gitcrawl`, `slacrawl`, `discrawl`, …)
— gitcrawl is to GitHub what ytcrawl is to YouTube — built on the shared
[crawlkit](https://github.com/openclaw/crawlkit) library.
Your agent becomes the router — send it a YouTube URL and it lands in a
searchable, on-device knowledge bundle. Never ingests the same video twice;
keeps up with new uploads forever.

```
Telegram/etc ──URL──▶ agent (router) ──▶ ytcrawl queue <url>
                                              │
              crawlctl / cron / manual ──▶ ytcrawl sync
                    │
        yt-dlp transcripts ──▶ OKF markdown bundle ──▶ qmd embed
```

- **Dedupe:** one shared yt-dlp `--download-archive` — a video is marked only
  after full success, so failures auto-retry.
- **Durability:** state lives in SQLite + the archive file, logic lives in the
  binary, the agent is stateless. Any component can die without losing work.
- **Resilience:** per-video failure isolation, flock run lock, retry +
  backoff, jittered schedules.
- **Bot-friendly:** randomized sleeps between requests and downloads,
  sequential-only fetching, per-run backfill caps (15 videos/channel/run),
  optional browser-cookies fallback.
- **Local-first:** QMD runs GGUF embedding models on-device; the bundle is
  plain markdown you own.

## Install

```bash
go install github.com/oioio-ai/ytcrawl/cmd/ytcrawl@latest
```

Prerequisites: `yt-dlp` (brew install yt-dlp). Optional: `qmd`
(`npm i -g @tobilu/qmd`) for local embedding search.

## Quick start

```bash
ytcrawl init                          # config + dirs
ytcrawl queue https://youtube.com/@somechannel
ytcrawl sync                          # first backfill (capped 15/run)
ytcrawl status

# search it (after qmd is installed and an embed ran)
qmd query "topic you remember from a video"
```

## Agent routing (OpenClaw skill)

Install the companion skill so your agent routes YouTube URLs automatically:

```bash
git clone https://github.com/oioio-ai/ytcrawl ~/.openclaw/workspace/skills/ytcrawl
```

Then just send it a video or channel URL — the agent runs
`ytcrawl queue <url>` and confirms. See [SKILL.md](SKILL.md).

## Scheduled syncs (crawlctl)

ytcrawl implements the crawlkit control contract:

```bash
ytcrawl metadata --json     # the manifest crawlctl discovers
crawlctl discover           # after adding "ytcrawl" to the controller config
crawlctl run ytcrawl        # locked, JSONL-logged refresh run
crawlctl install ytcrawl    # launchd/systemd schedule (replaces cron)
```

## Commands

| Command | Purpose |
| --- | --- |
| `init` | write config, create runtime dirs |
| `queue <url>...` | enqueue videos/channels |
| `channels add\|list\|remove` | manage subscriptions |
| `sync` | idempotent ingest pipeline |
| `status [--json]` | inventory + freshness |
| `runs [--limit N] [--json]` | recent sync run history |
| `doctor [--json]` | environment self-check |
| `metadata --json` | crawlkit control manifest |

## Configuration

`~/Library/Application Support/ytcrawl/config.toml` on macOS
(`${XDG_CONFIG_HOME:-~/.config}/ytcrawl/config.toml` on Linux;
override with `--config` or `YTCRAWL_CONFIG`):

```toml
max_per_run = 15                # videos per channel per sync run
jitter_seconds = 900            # random start delay for scheduled runs
min_sleep_seconds = 15          # pause between video ingests
max_sleep_seconds = 45
cookies_from_browser = ""       # e.g. "safari" if YouTube bot-walls
qmd_collection = "youtube"
```

See [SPEC.md](SPEC.md) for the full design contract.

## make

```bash
make build   # ./bin/ytcrawl
make test
make check   # fmt + vet + test
make install
```

## License

MIT