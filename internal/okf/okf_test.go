package okf

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const sampleSRT = `1
00:00:01,000 --> 00:00:03,000
<font color="#fff">Hello</font> world

2
00:00:03,000 --> 00:00:05,000
Hello world

3
00:00:05,000 --> 00:00:07,000
Second line
`

func TestCleanSubs(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "subs.srt")
	if err := os.WriteFile(p, []byte(sampleSRT), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := CleanSubs(p)
	if err != nil {
		t.Fatal(err)
	}
	want := "Hello world\nSecond line"
	if got != want {
		t.Errorf("CleanSubs = %q, want %q", got, want)
	}
}

const sampleInfo = `{
  "id": "dQw4w9WgXcQ",
  "title": "Test Video",
  "description": "A test",
  "upload_date": "20260821",
  "channel_id": "UCabc",
  "channel": "Test Channel",
  "webpage_url": "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
  "duration": 212
}`

func TestBuildVideoDoc(t *testing.T) {
	dir := t.TempDir()
	infoPath := filepath.Join(dir, "dQw4w9WgXcQ.info.json")
	if err := os.WriteFile(infoPath, []byte(sampleInfo), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dQw4w9WgXcQ.en.srt"), []byte(sampleSRT), 0o644); err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(dir, "bundle")
	out, err := BuildVideoDoc(infoPath, bundle, time.Date(2026, 8, 28, 3, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	doc := string(data)
	for _, want := range []string{
		"type: video",
		"id: dQw4w9WgXcQ",
		"channel: UCabc",
		`title: "Test Video"`,
		"published: 2026-08-21",
		"duration_sec: 212",
		"## Transcript",
		"Second line",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("doc missing %q\n%s", want, doc)
		}
	}
	if !strings.HasPrefix(doc, "---\n") {
		t.Errorf("doc missing frontmatter")
	}
}

func TestRegenerateIndexes(t *testing.T) {
	bundle := t.TempDir()
	vdir := filepath.Join(bundle, "UCabc", "videos")
	if err := os.MkdirAll(vdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vdir, "a.md"), []byte("---\ntitle: Alpha\npublished: 2026-08-01\nchannel_name: Test Channel\n---\n\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RegenerateIndexes(bundle, time.Date(2026, 8, 28, 3, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	root, err := os.ReadFile(filepath.Join(bundle, "index.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(root), "Test Channel") || !strings.Contains(string(root), "1 videos") {
		t.Errorf("root index unexpected:\n%s", root)
	}
	chanIdx, err := os.ReadFile(filepath.Join(bundle, "UCabc", "index.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(chanIdx), "[Alpha](videos/a.md)") {
		t.Errorf("channel index unexpected:\n%s", chanIdx)
	}
}