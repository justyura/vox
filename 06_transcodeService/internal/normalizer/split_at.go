package normalizer

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Segment 的起止时间相对于原音频，包含重叠部分，区间为 [Start, End)。
type Segment struct {
	Path       string
	Start, End time.Duration
}

// SplitAt 按切点切分已转码的 16 kHz WAV。调用方负责清理输出目录。
func (f *FFmpeg) SplitAt(ctx context.Context, src string, points []SplitPoint, outputDir string) ([]Segment, error) {
	const samplePeriod = time.Second / 16000
	const padding = 2 * time.Second

	// WAV 的 duration_ts 是采样点数，可避免小数秒舍入导致末片少一个采样点。
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-select_streams", "a:0",
		"-show_entries", "stream=time_base,duration_ts", "-of", "csv=p=0", src).Output()
	if err != nil {
		return nil, fmt.Errorf("probe audio: %w", err)
	}
	base, count, _ := strings.Cut(strings.TrimSpace(string(out)), ",")
	samples, err := strconv.ParseInt(count, 10, 64)
	if err != nil || base != "1/16000" || samples <= 0 {
		return nil, fmt.Errorf("expected non-empty 16 kHz WAV, got time base %q and duration %q", base, count)
	}
	duration := time.Duration(samples) * samplePeriod

	parts := make([]Segment, len(points)+1)
	parts[len(points)].End = duration
	var previous time.Duration
	for i, point := range points {
		if point.At <= previous || point.At >= duration || point.At%samplePeriod != 0 {
			return nil, fmt.Errorf("invalid split point %d at %s", i+1, point.At)
		}
		previous = point.At
		parts[i].End = point.At
		parts[i+1].Start = point.At
		if point.NeedsOverlap {
			parts[i].End = min(duration, point.At+padding)
			parts[i+1].Start = max(0, point.At-padding)
		}
	}

	dir, err := os.MkdirTemp(outputDir, "segments-*")
	if err != nil {
		return nil, fmt.Errorf("create segment directory: %w", err)
	}
	for i := range parts {
		part := &parts[i]
		part.Path = filepath.Join(dir, fmt.Sprintf("part-%010d.wav", i))
		// 先定位到整秒，再按采样点裁剪，避免每片都从头解码。
		seek := part.Start.Truncate(time.Second)
		filter := fmt.Sprintf("atrim=start_sample=%d:end_sample=%d,asetpts=PTS-STARTPTS",
			(part.Start-seek)/samplePeriod, (part.End-seek)/samplePeriod)
		cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-nostdin",
			"-ss", strconv.Itoa(int(seek/time.Second)), "-i", src, "-af", filter, part.Path)
		if log, err := cmd.CombinedOutput(); err != nil {
			os.RemoveAll(dir)
			return nil, fmt.Errorf("write segment %d: %w: %s", i+1, err, log)
		}
	}
	return parts, nil
}
