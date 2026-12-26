package elevenlabs

import (
	"slices"
	"testing"

	"github.com/justyura/vox/04_transcriberService/internal/transcript"
)

// Feature: 拼句子 — ElevenLabs 返回一个一个的词，我们拼成一句一句的字幕

// Scenario: 英文，遇到句号和问号就分句，笑声不算，最后一句没有标点也要留下
func TestToSegments_English(t *testing.T) {
	// Given: 两句完整的话，中间有笑声，最后一句没说完
	words := []elevenWord{
		{Text: "Hello", Type: "word", Start: 0, End: 0.5},
		{Text: " ", Type: "spacing"},
		{Text: "world.", Type: "word", Start: 0.5, End: 1},
		{Text: "(laughs)", Type: "audio_event", Start: 1, End: 2},
		{Text: " ", Type: "spacing"},
		{Text: "Ready?", Type: "word", Start: 2, End: 2.5},
		{Text: " ", Type: "spacing"},
		{Text: "Yes", Type: "word", Start: 3, End: 3.5},
	}

	// When: 拼成句子
	got := toSegments(words)

	// Then: 三句话，时间是每句第一个词的开始到最后一个词的结束
	want := []transcript.Segment{
		{StartMS: 0, EndMS: 1000, Text: "Hello world."},
		{StartMS: 2000, EndMS: 2500, Text: "Ready?"},
		{StartMS: 3000, EndMS: 3500, Text: "Yes"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("得到 %v\n想要 %v", got, want)
	}
}

// Scenario: 中文，遇到 。？！ 也要分句
func TestToSegments_Chinese(t *testing.T) {
	// Given: 三句很短的中文
	words := []elevenWord{
		{Text: "你", Type: "word", Start: 0, End: 0.5},
		{Text: "好。", Type: "word", Start: 0.5, End: 1},
		{Text: "在", Type: "word", Start: 1, End: 1.5},
		{Text: "吗？", Type: "word", Start: 1.5, End: 2},
		{Text: "在！", Type: "word", Start: 2, End: 2.5},
	}

	// When: 拼成句子
	got := toSegments(words)

	// Then: 分成三句
	want := []transcript.Segment{
		{StartMS: 0, EndMS: 1000, Text: "你好。"},
		{StartMS: 1000, EndMS: 2000, Text: "在吗？"},
		{StartMS: 2000, EndMS: 2500, Text: "在！"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("得到 %v\n想要 %v", got, want)
	}
}

// Scenario: 一直没有标点，超过 15 秒也要分句
func TestToSegments_LongSentence(t *testing.T) {
	// Given: 三个词，第二个词结束时已经 16 秒
	words := []elevenWord{
		{Text: "one", Type: "word", Start: 0, End: 8},
		{Text: " ", Type: "spacing"},
		{Text: "two", Type: "word", Start: 8, End: 16},
		{Text: " ", Type: "spacing"},
		{Text: "three", Type: "word", Start: 16, End: 17},
	}

	// When: 拼成句子
	got := toSegments(words)

	// Then: 在第二个词后面分开
	want := []transcript.Segment{
		{StartMS: 0, EndMS: 16000, Text: "one two"},
		{StartMS: 16000, EndMS: 17000, Text: "three"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("得到 %v\n想要 %v", got, want)
	}
}
