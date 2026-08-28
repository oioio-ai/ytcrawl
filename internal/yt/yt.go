// Package yt wraps the yt-dlp provider surface: URL classification,
// channel listing, throttled transcript ingestion, and archive dedupe.
// All provider knowledge stays here — crawlkit never learns what YouTube is.
package yt

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Kind classifies an ingested URL for the queue.
type Kind string

const (
	KindVideo   Kind = "video"
	KindChannel Kind = "channel"
	KindUnknown Kind = "unknown"
)

var ytHosts = map[string]bool{
	"youtube.com": true, "www.youtube.com": true, "m.youtube.com": true,
	"music.youtube.com": true, "youtu.be": true,
}

// ClassifyURL returns the queue kind and the original URL for any
// YouTube video, short, channel, or playlist link.
func ClassifyURL(raw string) (Kind, string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return KindUnknown, raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return KindUnknown, raw
	}
	if !ytHosts[strings.ToLower(u.Hostname())] {
		return KindUnknown, raw
	}
	path := strings.TrimRight(u.Path, "/")
	switch {
	case u.Hostname() == "youtu.be" && strings.Count(path, "/") <= 1 && len(strings.Trim(path, "/")) == 11:
		return KindVideo, raw
	case path == "/watch" && u.Query().Get("v") != "":
		return KindVideo, raw
	case strings.HasPrefix(path, "/shorts/"):
		return KindVideo, raw
	case strings.HasPrefix(path, "/live/"):
		return KindVideo, raw
	case strings.HasPrefix(path, "/@"),
		strings.HasPrefix(path, "/channel/"),
		strings.HasPrefix(path, "/c/"),
		strings.HasPrefix(path, "/user/"),
		u.Query().Get("list") != "":
		return KindChannel, raw
	}
	return KindUnknown, raw
}

// Version returns the yt-dlp version string, or an error when missing.
func Version(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "yt-dlp", "--version").Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// ChannelVideoIDs lists current video IDs for a channel or playlist.
func ChannelVideoIDs(ctx context.Context, channelURL string) ([]string, error) {
	cmd := exec.CommandContext(ctx, "yt-dlp", "--flat-playlist", "--print", "id", channelURL)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", channelURL, err)
	}
	var ids []string
	for _, line := range strings.Split(string(out), "\n") {
		if id := strings.TrimSpace(line); id != "" {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// Ingest downloads metadata + subtitles for one video into workDir using
// the shared download-archive for dedupe, and returns the info.json path.
// Note: with --skip-download, yt-dlp does NOT write --download-archive lines
// (marking happens in the download step, which never runs). The caller marks
// the archive via MarkArchive after the full ingest+transform succeeds, so
// failed ingests are retried on a later run.
func Ingest(ctx context.Context, rawURL, archivePath, workDir, cookiesFrom string) (string, error) {
	args := []string{
		"--skip-download", "--write-info-json",
		"--write-subs", "--write-auto-subs", "--sub-langs", "en.*", "--convert-subs", "srt",
		"--sleep-requests", "1",
		"--min-sleep-interval", "15", "--max-sleep-interval", "45",
		"--sleep-subtitles", "5", "--limit-rate", "2M",
		"--retries", "10", "--extractor-retries", "5", "--file-access-retries", "10",
		"--no-progress",
		"--download-archive", archivePath,
		"-P", workDir,
		rawURL,
	}
	if cookiesFrom != "" {
		args = append(args[:1], append([]string{"--cookies-from-browser", cookiesFrom}, args[1:]...)...)
	}
	cmd := exec.CommandContext(ctx, "yt-dlp", args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("yt-dlp %s: %w: %s", rawURL, err, tail(string(out), 400))
	}
	matches, err := filepath.Glob(filepath.Join(workDir, "*.info.json"))
	if err != nil || len(matches) == 0 {
		return "", fmt.Errorf("yt-dlp %s: no info.json produced", rawURL)
	}
	return matches[0], nil
}

// UnmarkArchive removes the archive line for a video whose ingest succeeded
// but whose transform failed, so the next run retries the whole video.
func UnmarkArchive(archivePath, id string) error {
	return filterArchive(archivePath, id)
}

// MarkArchive adds the archive line for a video whose ingest+transform fully
// succeeded, making it the dedupe record for future syncs.
func MarkArchive(archivePath, id string) error {
	line := "youtube " + id
	f, err := os.OpenFile(archivePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.WriteString(line + "\n"); err != nil {
		return err
	}
	return nil
}

// VideoIDFromInfo reads the video id from a yt-dlp info.json. The file name
// is not reliable: the default output template includes the video title.
func VideoIDFromInfo(infoPath string) (string, error) {
	data, err := os.ReadFile(infoPath)
	if err != nil {
		return "", err
	}
	var info struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(data, &info); err != nil {
		return "", fmt.Errorf("parse info.json %s: %w", infoPath, err)
	}
	return info.ID, nil
}

func filterArchive(archivePath, id string) error {
	line := "youtube " + id
	in, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer in.Close()
	var kept []string
	sc := bufio.NewScanner(in)
	for sc.Scan() {
		if sc.Text() != line {
			kept = append(kept, sc.Text())
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	tmp := archivePath + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.Join(kept, "\n")+"\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, archivePath)
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}
