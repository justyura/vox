package transcript

import (
	"errors"
	"fmt"
	"strings"
)

// Part 的起止时间相对原录音，Result 中的字幕时间相对这片音频。
type Part struct {
	Index   int
	StartMS int64
	EndMS   int64
	Result  Result
}

// Merge 按切片编号拼接全文，把每句字幕的起止时间还原到原录音上。
func Merge(parts []Part) (Result, error) {
	if len(parts) == 0 {
		return Result{}, errors.New("no transcript parts to merge")
	}

	// 06 从 0 连续编号。直接按编号放回原位，不改变调用方的切片顺序。
	ordered := make([]*Part, len(parts))
	for i := range parts {
		index := parts[i].Index
		if index < 0 || index >= len(parts) || ordered[index] != nil {
			return Result{}, fmt.Errorf("invalid or duplicate part index %d", index)
		}
		ordered[index] = &parts[i]
	}

	var merged Result
	var texts []string
	for i, part := range ordered {
		if part.StartMS < 0 || part.EndMS <= part.StartMS {
			return Result{}, fmt.Errorf("invalid time range for part %d", part.Index)
		}
		result := part.Result
		if i > 0 && part.StartMS < ordered[i-1].EndMS {
			result = trimOverlap(ordered[i-1], part)
		}
		if text := strings.TrimSpace(result.Text); text != "" {
			texts = append(texts, text)
		}
		for _, line := range result.Segments {
			merged.Segments = append(merged.Segments, line.shifted(part.StartMS))
		}
	}
	merged.Text = strings.Join(texts, " ")
	return merged, nil
}

func (s Segment) shifted(offsetMS int64) Segment {
	s.StartMS += offsetMS
	s.EndMS += offsetMS
	return s
}

// temporalIoU 计算两句字幕在原录音上的时间交集占并集的比例。
func temporalIoU(a, b Segment) float64 {
	intersection := min(a.EndMS, b.EndMS) - max(a.StartMS, b.StartMS)
	if intersection <= 0 {
		return 0
	}
	union := max(a.EndMS, b.EndMS) - min(a.StartMS, b.StartMS)
	return float64(intersection) / float64(union)
}

// 仅去掉后一片开头文字相同、时间高度重合的字幕，保留前一片的时间戳。
func trimOverlap(previous, current *Part) Result {
	const minIoU = 0.60 // 两句都长 1 秒时，最多允许错开 250 毫秒。
	result := current.Result
	for _, line := range previous.Result.Segments {
		if len(result.Segments) == 0 {
			break
		}
		first := result.Segments[0]
		if line.Text != first.Text {
			continue
		}
		if temporalIoU(line.shifted(previous.StartMS), first.shifted(current.StartMS)) < minIoU {
			continue
		}
		// 全文和字幕来自引擎的两个字段，无法对齐时保留原文。
		rest, ok := strings.CutPrefix(strings.TrimSpace(result.Text), first.Text)
		if !ok {
			break
		}
		result.Text = rest
		result.Segments = result.Segments[1:]
	}
	return result
}
