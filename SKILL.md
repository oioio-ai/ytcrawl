---
name: ytcrawl
description: Route YouTube URLs to the ytcrawl CLI, which durably queues and ingests videos/channels into a local OKF bundle with QMD embedding search. Never ingests the same video twice.
metadata:
  openclaw:
    emoji: 📼
    os: [darwin, linux]
    requires:
      bins: [ytcrawl, yt-dlp]
    homepage: https://github.com/oioio-ai/ytcrawl
---

# ytcrawl

Local-first YouTube archive crawler (openclaw crawl-app family, crawlkit-based).
The agent is a **stateless router**: it classifies YouTube URLs, hands them to
the `ytcrawl` binary, and reports back. All state lives in ytcrawl's SQLite
database and archive file.

## Router behavior (when the user sends a YouTube URL)

Inspect incoming messages for YouTube URLs
(`youtube.com/watch?v=…`, `youtu.be/…`, `/shorts/…`, `youtube.com/@handle`,
`/channel/…`, `/c/…`, `/playlist?list=…`):

1. **Video or channel URL** — run:

   ```bash
   ytcrawl queue '<url>'
   ```

   The binary classifies the URL (video vs channel/playlist) and returns a
   one-line confirmation. Repeat that confirmation to the user.

2. **Channel URL** — additionally mention that a channel subscription was
   created and backfill is capped at 15 videos per sync run
   (`max_per_run` in config).

3. **Anything else** — ignore / normal chat.

If the user wants it **now** (low latency), offer to run:

```bash
ytcrawl sync --no-jitter        # full pipeline; safe to re-run anytime
```

otherwise the scheduled sync (crawlctl or cron) picks it up.

## Useful commands

```bash
ytcrawl status            # channels, archived videos, queue, freshness
ytcrawl status --json     # machine-readable (crawlkit control.Status)
ytcrawl doctor            # check yt-dlp/qmd/config/archive health
ytcrawl channels list     # current subscriptions
ytcrawl sync --no-qmd     # ingest without the qmd embed step
```

## Search

After a sync with qmd installed:

```bash
qmd query "topic you remember from a video"
```

Embeddings run locally (GGUF, on-device) — no cloud calls.

## Scheduling

Preferred: `crawlctl install ytcrawl` (launchd/systemd, single-process lock).
Alternative: an OpenClaw cron job (isolated run every 6h) running
`ytcrawl sync` and summarizing the printed `ingested/failed` counts.

## Notes

- Syncs are idempotent and flock-protected; killed runs resume.
- A video only enters the archive after full success, so failures retry
  automatically next run.
- If YouTube bot-walls appear ("confirm you're not a bot"), suggest setting
  `cookies_from_browser = "safari"` (or chrome/firefox) in
  `~/.config/ytcrawl/config.toml`.