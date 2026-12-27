package normalizer

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// SplitPoint 使用相对于原音频起点的时间。找不到停顿时，后续切片需要保留重叠。
type SplitPoint struct {
	At           time.Duration
	NeedsOverlap bool
}

type silence struct {
	start, end time.Duration
}

// FindSplitPoints 在已转码的 WAV 中为每个固定间隔寻找最近的停顿。
func (f *FFmpeg) FindSplitPoints(ctx context.Context, src string, interval time.Duration) ([]SplitPoint, error) {
	const samplePeriod = time.Second / 16000
	if interval <= 0 || interval%samplePeriod != 0 {
		return nil, fmt.Errorf("invalid segment duration for 16 kHz audio: %s", interval)
	}
	duration, pauses, err := detectSilence(ctx, src)
	if err != nil {
		return nil, err
	}

	// 限制相邻搜索窗口不重叠。目标始终以原音频起点为准，避免偏移累积。
	window := min(10*time.Second, (interval-1)/2)
	var points []SplitPoint
	for target := interval; target < duration; target += interval {
		point := SplitPoint{At: target, NeedsOverlap: true}
		for len(pauses) > 0 && pauses[0].end < target-window {
			pauses = pauses[1:]
		}
		for _, pause := range pauses {
			if pause.start > target+window {
				break
			}
			// 长静音可能覆盖整个搜索窗口，只取窗口内的中点。
			start, end := max(pause.start, target-window), min(pause.end, target+window)
			at := ((start + end) / 2).Round(samplePeriod)
			if at <= 0 || at >= duration || end-start < 300*time.Millisecond {
				continue
			}
			if point.NeedsOverlap || (at-target).Abs() < (point.At-target).Abs() {
				point = SplitPoint{At: at}
			}
		}
		points = append(points, point)
	}
	return points, nil
}

// 一次扫描同时取得静音区间和音频总时长。标准输出读取滤镜元数据，
// 标准错误读取 FFmpeg 的进度字段，避免解析面向人的日志格式。
func detectSilence(ctx context.Context, src string) (time.Duration, []silence, error) {
	cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-i", src,
		"-af", "silencedetect=n=-35dB:d=0.3,ametadata=mode=print:file=-",
		"-progress", "pipe:2", "-f", "null", "-")
	var progress bytes.Buffer
	cmd.Stderr = &progress
	metadata, err := cmd.Output()
	if err != nil {
		return 0, nil, fmt.Errorf("detect silence: %w: %s", err, progress.String())
	}

	var duration time.Duration
	for line := range strings.SplitSeq(progress.String(), "\n") {
		if value, ok := strings.CutPrefix(line, "out_time_us="); ok && value != "N/A" {
			duration, err = time.ParseDuration(value + "us")
			if err != nil {
				return 0, nil, err
			}
		}
	}
	if duration <= 0 {
		return 0, nil, fmt.Errorf("missing audio duration: %s", src)
	}

	var pauses []silence
	for line := range strings.SplitSeq(string(metadata), "\n") {
		key, value, _ := strings.Cut(line, "=")
		if key != "lavfi.silence_start" && key != "lavfi.silence_end" {
			continue
		}
		seconds, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return 0, nil, err
		}
		at := time.Duration(seconds * float64(time.Second))
		if key == "lavfi.silence_start" {
			// 末尾静音之后没有下一帧，FFmpeg 不会输出对应的 silence_end。
			pauses = append(pauses, silence{start: at, end: duration})
		} else if len(pauses) > 0 {
			pauses[len(pauses)-1].end = at
		}
	}
	return duration, pauses, nil
}
