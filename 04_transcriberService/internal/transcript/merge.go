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

// 只删后一片开头与前一片文字、起止时间都相同的字幕，保留说话人真正的重复。
func trimOverlap(previous, current *Part) Result {
	result := current.Result
	for _, line := range previous.Result.Segments {
		if len(result.Segments) == 0 {
			break
		}
		first := result.Segments[0]
		if line.shifted(previous.StartMS) != first.shifted(current.StartMS) {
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
