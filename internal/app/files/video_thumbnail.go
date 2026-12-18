package files

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

const (
	videoThumbnailTimeout       = 5 * time.Second
	videoThumbnailMaxInputBytes = 200 << 20 // 200MB; at this stage larger files skip the fallback to avoid blocking sends.
	videoThumbnailMaxConcurrent = 2
)

// acquireThumbReadSlot bounds how many 200 MiB video blobs can be materialized
// in memory concurrently before the ffmpeg slot is acquired.
func (s *Service) acquireThumbReadSlot(ctx context.Context) (func(), error) {
	if s == nil || s.thumbsReadSlots == nil {
		return func() {}, nil
	}
	select {
	case s.thumbsReadSlots <- struct{}{}:
		return func() { <-s.thumbsReadSlots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// VideoThumbnailer extracts a static thumbnail from video bytes. An implementation must be able to fail gracefully without affecting the original send flow.
type VideoThumbnailer interface {
	Extract(ctx context.Context, data []byte, mimeType string) ([]byte, error)
}

// FFmpegVideoThumbnailer uses the local ffmpeg to extract the first frame as JPEG.
type FFmpegVideoThumbnailer struct {
	path    string
	timeout time.Duration
	slots   chan struct{}
}

// NewFFmpegVideoThumbnailer returns a frame extractor based on the ffmpeg in PATH.
func NewFFmpegVideoThumbnailer() (*FFmpegVideoThumbnailer, error) {
	path, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, err
	}
	return &FFmpegVideoThumbnailer{
		path:    path,
		timeout: videoThumbnailTimeout,
		slots:   make(chan struct{}, videoThumbnailMaxConcurrent),
	}, nil
}

// Extract extracts the first frame and outputs JPEG bytes.
func (t *FFmpegVideoThumbnailer) Extract(ctx context.Context, data []byte, mimeType string) ([]byte, error) {
	if t == nil || t.path == "" {
		return nil, fmt.Errorf("ffmpeg thumbnailer unavailable")
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("empty video data")
	}
	if len(data) > videoThumbnailMaxInputBytes {
		return nil, fmt.Errorf("video too large for thumbnail fallback: %d bytes", len(data))
	}
	select {
	case t.slots <- struct{}{}:
		defer func() { <-t.slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	mimeType = strings.ToLower(strings.TrimSpace(mimeType))
	if i := strings.IndexByte(mimeType, ';'); i >= 0 {
		mimeType = strings.TrimSpace(mimeType[:i])
	}
	inputFormat := videoInputFormat(mimeType)
	if inputFormat == "" {
		return nil, fmt.Errorf("unsupported video type for thumbnail: %q", mimeType)
	}

	runCtx, cancel := context.WithTimeout(ctx, t.timeout)
	defer cancel()

	input, err := os.CreateTemp("", "telesrv-video-*"+videoTempExt(mimeType))
	if err != nil {
		return nil, fmt.Errorf("create temp video: %w", err)
	}
	inputPath := input.Name()
	defer os.Remove(inputPath)
	if _, err := input.Write(data); err != nil {
		input.Close()
		return nil, fmt.Errorf("write temp video: %w", err)
	}
	if err := input.Close(); err != nil {
		return nil, fmt.Errorf("close temp video: %w", err)
	}

	output, err := os.CreateTemp("", "telesrv-video-thumb-*.jpg")
	if err != nil {
		return nil, fmt.Errorf("create temp thumbnail: %w", err)
	}
	outputPath := output.Name()
	output.Close()
	defer os.Remove(outputPath)

	cmd := exec.CommandContext(runCtx, t.path, videoThumbnailArgs(inputPath, outputPath, inputFormat)...)
	stderr, err := cmd.CombinedOutput()
	if runCtx.Err() != nil {
		return nil, runCtx.Err()
	}
	if err != nil {
		msg := strings.TrimSpace(string(stderr))
		if msg != "" {
			return nil, fmt.Errorf("ffmpeg extract thumbnail: %w: %s", err, msg)
		}
		return nil, fmt.Errorf("ffmpeg extract thumbnail: %w", err)
	}
	thumb, err := os.ReadFile(outputPath)
	if err != nil {
		return nil, fmt.Errorf("read thumbnail: %w", err)
	}
	if len(thumb) == 0 {
		return nil, fmt.Errorf("ffmpeg produced empty thumbnail")
	}
	return thumb, nil
}

// videoThumbnailArgs builds the fixed, protocol-restricted ffmpeg argument
// vector. The input format comes from the MIME allowlist and the only allowed
// protocols are the local temp file (and crypto for encrypted containers);
// network and pipe protocols are never reachable from uploaded bytes.
func videoThumbnailArgs(inputPath, outputPath, inputFormat string) []string {
	return []string{
		"-hide_banner",
		"-loglevel", "error",
		"-nostdin",
		"-y",
		"-protocol_whitelist", "file,crypto",
		"-f", inputFormat,
		"-i", inputPath,
		"-map", "0:v:0",
		"-frames:v", "1",
		"-an",
		"-vf", "scale=320:320:force_original_aspect_ratio=decrease",
		"-q:v", "3",
		outputPath,
	}
}

func videoInputFormat(mimeType string) string {
	switch mimeType {
	case "video/mp4":
		return "mp4"
	case "video/quicktime":
		return "mov"
	case "video/webm":
		return "webm"
	case "video/x-matroska", "video/matroska":
		return "matroska"
	case "video/x-msvideo", "video/avi":
		return "avi"
	case "video/mpeg":
		return "mpeg"
	case "video/3gpp":
		return "3gp"
	case "video/ogg":
		return "ogg"
	case "video/x-flv":
		return "flv"
	default:
		return ""
	}
}

func videoTempExt(mimeType string) string {
	switch strings.ToLower(strings.TrimSpace(mimeType)) {
	case "video/mp4":
		return ".mp4"
	case "video/quicktime":
		return ".mov"
	case "video/webm":
		return ".webm"
	default:
		return ".bin"
	}
}
