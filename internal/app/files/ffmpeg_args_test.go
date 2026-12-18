package files

import (
	"context"
	"strings"
	"testing"
	"time"
)

func containsFlag(args []string, flag, value string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag && args[i+1] == value {
			return true
		}
	}
	return false
}

func TestVideoThumbnailArgsRestrictProtocolsAndFormat(t *testing.T) {
	args := videoThumbnailArgs("/tmp/in.mp4", "/tmp/out.jpg", "mp4")
	if !containsFlag(args, "-protocol_whitelist", "file,crypto") {
		t.Fatalf("video args missing protocol whitelist: %v", args)
	}
	if !containsFlag(args, "-f", "mp4") || !containsFlag(args, "-i", "/tmp/in.mp4") {
		t.Fatalf("video args missing fixed format/input: %v", args)
	}
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, " -nostdin ") || strings.Contains(joined, "concat") || strings.Contains(joined, "https") {
		t.Fatalf("video args = %s", joined)
	}
}

func TestGIFTranscodeArgsRestrictProtocolsAndFormat(t *testing.T) {
	args := gifTranscodeArgs("/tmp/in.gif", "/tmp/out.mp4")
	if !containsFlag(args, "-protocol_whitelist", "file,crypto") || !containsFlag(args, "-f", "gif") ||
		!containsFlag(args, "-i", "/tmp/in.gif") || !containsFlag(args, "-movflags", "+faststart") {
		t.Fatalf("gif args = %v", args)
	}
	probe := gifProbeArgs("/tmp/out.mp4")
	if !containsFlag(probe, "-protocol_whitelist", "file") {
		t.Fatalf("gif probe args = %v", probe)
	}
}

func TestVideoInputFormatAllowlist(t *testing.T) {
	want := map[string]string{
		"video/mp4":        "mp4",
		"video/quicktime":  "mov",
		"video/webm":       "webm",
		"video/x-matroska": "matroska",
		"video/matroska":   "matroska",
		"video/x-msvideo":  "avi",
		"video/mpeg":       "mpeg",
		"video/3gpp":       "3gp",
		"video/ogg":        "ogg",
		"video/x-flv":      "flv",
	}
	for mime, format := range want {
		if got := videoInputFormat(mime); got != format {
			t.Errorf("videoInputFormat(%q) = %q, want %q", mime, got, format)
		}
	}
	for _, mime := range []string{"", "application/octet-stream", "text/plain", "video/unknown", "image/gif"} {
		if got := videoInputFormat(mime); got != "" {
			t.Errorf("videoInputFormat(%q) = %q, want unsupported", mime, got)
		}
	}
}

func TestFFmpegVideoThumbnailerRejectsUnknownMime(t *testing.T) {
	thumbnailer := &FFmpegVideoThumbnailer{
		path:    "ffmpeg",
		timeout: time.Second,
		slots:   make(chan struct{}, 1),
	}
	if _, err := thumbnailer.Extract(context.Background(), []byte("not a video"), "application/octet-stream"); err == nil ||
		!strings.Contains(err.Error(), "unsupported video type") {
		t.Fatalf("Extract unknown MIME err = %v, want unsupported video type", err)
	}
	if _, err := thumbnailer.Extract(context.Background(), nil, "video/mp4"); err == nil {
		t.Fatal("Extract accepted empty video data")
	}
}
