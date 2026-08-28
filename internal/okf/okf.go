// Package okf turns yt-dlp artifacts into Open Knowledge Format docs and
// regenerates progressive-disclosure index files for the bundle.
package okf

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	cueTiming = regexp.MustCompile(`-->`)
	cueIndex  = regexp.MustCompile(`^\d+$`)
	stripTags = regexp.MustCompile(`<[^>]+>`)
	metaNoise = regexp.MustCompile(`^(NOTE|Kind:|Language:|Style:|Region:)`)
)

// CleanSubs converts SRT/VTT subtitle text into plain prose: drops headers,
// cue timings, inline tags, and rolling-caption duplicates.
func CleanSubs(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var lines []string
	for _, raw := range strings.Split(string(data), "\n") {
		s := strings.TrimSpace(raw)
		if s == "" || s == "WEBVTT" || metaNoise.MatchString(s) {
			continue
		}
		if cueTiming.MatchString(s) || cueIndex.MatchString(s) {
			continue
		}
		s = strings.TrimSpace(stripTags.ReplaceAllString(s, ""))
		if s == "" || (len(lines) > 0 && lines[len(lines)-1] == s) {
			continue
		}
		lines = append(lines, s)
	}
	return strings.Join(lines, "\n"), nil
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// BuildVideoDoc reads a yt-dlp info.json plus any subtitle files in the same
// directory and writes bundles/<channel>/videos/<id>.md. Returns the path.
func BuildVideoDoc(infoPath, bundleDir string, now time.Time) (string, error) {
	raw, err := os.ReadFile(infoPath)
	if err != nil {
		return "", err
	}
	var info map[string]any
	if err := json.Unmarshal(raw, &info); err != nil {
		return "", fmt.Errorf("parse info.json: %w", err)
	}
	str := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := info[k].(string); ok && v != "" {
				return v
			}
		}
		return ""
	}
	num := func(k string) int64 {
		if v, ok := info[k].(float64); ok {
			return int64(v)
		}
		return 0
	}

	id := str("id")
	if id == "" {
		return "", fmt.Errorf("info.json missing id")
	}
	title := str("title")
	if title == "" {
		title = id
	}
	url := str("webpage_url")
	if url == "" {
		url = "https://www.youtube.com/watch?v=" + id
	}
	channel := str("channel_id", "uploader_id")
	if channel == "" {
		channel = "unknown"
	}
	channelName := str("channel", "uploader")
	if channelName == "" {
		channelName = "unknown"
	}
	published := str("upload_date")
	if t, err := time.Parse("20060102", published); err == nil {
		published = t.Format("2006-01-02")
	}

	// Prefer .srt (converted) over .vtt.
	dir := filepath.Dir(infoPath)
	var transcript string
	for _, pattern := range []string{"*.srt", "*.vtt"} {
		matches, _ := filepath.Glob(filepath.Join(dir, pattern))
		sort.Strings(matches)
		if len(matches) > 0 {
			if text, err := CleanSubs(matches[0]); err == nil {
				transcript = text
			}
			break
		}
	}
	description := strings.TrimSpace(str("description"))

	fm := []string{
		"---",
		"type: video",
		"id: " + id,
		"channel: " + channel,
		"channel_name: " + quote(channelName),
		"title: " + quote(title),
		"url: " + url,
		"published: " + published,
		fmt.Sprintf("duration_sec: %d", num("duration")),
		"generated: " + now.UTC().Format("2006-01-02T15:04:05Z"),
		"status: current",
		"sources:",
		"  - kind: youtube",
		"    id: " + id,
		"    credibility: official",
		"---",
	}
	body := fmt.Sprintf("# %s\n\n%s\n\n## Transcript\n\n%s\n", title, description, transcript)

	outDir := filepath.Join(bundleDir, channel, "videos")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", err
	}
	out := filepath.Join(outDir, id+".md")
	doc := strings.Join(fm, "\n") + "\n\n" + body
	if err := os.WriteFile(out, []byte(doc), 0o644); err != nil {
		return "", err
	}
	return out, nil
}

// frontField scans the YAML frontmatter block of a doc for one key.
func frontField(path, key string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	inBlock := false
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimRight(line, "\r")
		if trimmed == "---" {
			if inBlock {
				break
			}
			inBlock = true
			continue
		}
		if !inBlock {
			continue
		}
		if v, ok := strings.CutPrefix(trimmed, key+":"); ok {
			return strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return ""
}

// RegenerateIndexes rewrites index.md at the bundle and channel levels
// (OKF progressive disclosure).
func RegenerateIndexes(bundleDir string, now time.Time) error {
	entries, err := os.ReadDir(bundleDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	stamp := now.UTC().Format("2006-01-02T15:04:05Z")
	type channelRow struct {
		name  string
		dir   string
		count int
	}
	var channels []channelRow
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		vdir := filepath.Join(bundleDir, entry.Name(), "videos")
		mds, err := filepath.Glob(filepath.Join(vdir, "*.md"))
		if err != nil || len(mds) == 0 {
			continue
		}
		sort.Strings(mds)
		name := entry.Name()
		var list []string
		for _, md := range mds {
			title := frontField(md, "title")
			if title == "" {
				title = strings.TrimSuffix(filepath.Base(md), ".md")
			}
			published := frontField(md, "published")
			if name == entry.Name() {
				if cn := frontField(md, "channel_name"); cn != "" {
					name = cn
				}
			}
			line := fmt.Sprintf("- [%s](videos/%s)", title, filepath.Base(md))
			if published != "" {
				line += " — " + published
			}
			list = append(list, line)
		}
		var b strings.Builder
		fmt.Fprintf(&b, "# %s\n\n%d videos. Generated %s.\n\n", name, len(mds), stamp)
		b.WriteString(strings.Join(list, "\n") + "\n")
		if err := os.WriteFile(filepath.Join(bundleDir, entry.Name(), "index.md"), []byte(b.String()), 0o644); err != nil {
			return err
		}
		channels = append(channels, channelRow{name: name, dir: entry.Name(), count: len(mds)})
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# YouTube OKF Bundle\n\nGenerated %s.\n\n", stamp)
	for _, c := range channels {
		fmt.Fprintf(&b, "- [%s](%s/index.md) — %d videos\n", c.name, c.dir, c.count)
	}
	return os.WriteFile(filepath.Join(bundleDir, "index.md"), []byte(b.String()), 0o644)
}
