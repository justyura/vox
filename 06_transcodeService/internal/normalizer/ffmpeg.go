package normalizer

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

type FFmpeg struct{}

func New() *FFmpeg {
	return &FFmpeg{}
}

func (f *FFmpeg) Normalize(ctx context.Context, src string) (string, error) {
	dst, err := os.CreateTemp("", "normalized-*.wav")
	if err != nil {
		return "", fmt.Errorf("create temp: %w", err)
	}
	dstPath := dst.Name()
	dst.Close()
	args := []string{"-vn", "-i", src, "-ar", "16000", "-ac", "1", dstPath, "-y"}
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)

	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		os.Remove(dstPath)
		return "", fmt.Errorf("ffmpeg: %w: %s", err, stderr.String())
	}

	return dstPath, nil
}

// Split 按时间顺序切分已转码的 WAV。调用方负责清理输出目录。
func (f *FFmpeg) Split(ctx context.Context, src string, duration time.Duration, outputDir string) ([]string, error) {
	const samplePeriod = time.Second / 16000
	if duration <= 0 || duration%samplePeriod != 0 {
		return nil, fmt.Errorf("invalid segment duration for 16 kHz audio: %s", duration)
	}
	src, err := filepath.Abs(src)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(outputDir, "segments-*")
	if err != nil {
		return nil, fmt.Errorf("create segment directory: %w", err)
	}

	// FFmpeg 只能在音频帧边界切片。让一帧恰好对应一片，末帧不补静音。
	filter := fmt.Sprintf("asetnsamples=n=%d:p=0", duration/samplePeriod)
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-nostdin", "-i", src,
		"-af", filter, "-f", "segment", "-segment_time", fmt.Sprintf("%.7f", duration.Seconds()),
		"-reset_timestamps", "1", "part-%010d.wav")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("split audio: %w: %s", err, out)
	}

	// ReadDir 按文件名排序，编号补零后即为时间顺序。
	entries, err := os.ReadDir(dir)
	if err != nil {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("read segments: %w", err)
	}
	parts := make([]string, len(entries))
	for i, entry := range entries {
		parts[i] = filepath.Join(dir, entry.Name())
	}
	return parts, nil
}
