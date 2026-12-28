package transcript

import (
	"slices"
	"testing"
)

// 06 在第 117.6 秒的静音处切开录音。第 2 片先转写完，两片没有重叠。
func TestMerge_RestoresTimeline(t *testing.T) {
	first := Part{
		Index: 0, StartMS: 0, EndMS: 117_600,
		Result: Result{
			Text: "Ready?",
			Segments: []Segment{
				{StartMS: 115_000, EndMS: 116_500, Text: "Ready?"},
			},
		},
	}
	second := Part{
		Index: 1, StartMS: 117_600, EndMS: 240_000,
		Result: Result{
			Text: "Yes. Let's go.",
			Segments: []Segment{
				{StartMS: 400, EndMS: 900, Text: "Yes."},
				{StartMS: 7_000, EndMS: 8_500, Text: "Let's go."},
			},
		},
	}

	parts := []Part{second, first}
	got, err := Merge(parts)
	if err != nil {
		t.Fatal(err)
	}
	// 重试时还要用原始切片，不能把时间偏移再加一次。
	if parts[0].Index != 1 || parts[0].Result.Segments[0].StartMS != 400 {
		t.Error("合并不应修改输入顺序或片内时间戳")
	}
	if got.Text != "Ready? Yes. Let's go." {
		t.Errorf("全文应按录音顺序拼接，实际为 %q", got.Text)
	}

	// 第 2 片的第 7 秒，对应原录音的第 124.6 秒。每句话的起止时间都要换算。
	want := []Segment{
		{StartMS: 115_000, EndMS: 116_500, Text: "Ready?"},
		{StartMS: 118_000, EndMS: 118_500, Text: "Yes."},
		{StartMS: 124_600, EndMS: 126_100, Text: "Let's go."},
	}
	if !slices.Equal(got.Segments, want) {
		t.Errorf("字幕应使用原录音的时间戳\n实际 %+v\n期望 %+v", got.Segments, want)
	}
}

// 两片在 118～122 秒重叠。第 119 秒的 Yes. 被识别了两次，第 125 秒又说了一次。
func TestMerge_OverlappingSpeech(t *testing.T) {
	first := Part{
		Index: 0, StartMS: 0, EndMS: 122_000,
		Result: Result{
			Text: "Ready? Yes.",
			Segments: []Segment{
				{StartMS: 116_000, EndMS: 117_000, Text: "Ready?"},
				{StartMS: 119_000, EndMS: 120_000, Text: "Yes."},
			},
		},
	}
	second := Part{
		Index: 1, StartMS: 118_000, EndMS: 240_000,
		Result: Result{
			Text: "Yes. Yes.",
			Segments: []Segment{
				{StartMS: 1_000, EndMS: 2_000, Text: "Yes."},
				{StartMS: 7_000, EndMS: 8_000, Text: "Yes."},
			},
		},
	}

	got, err := Merge([]Part{first, second})
	if err != nil {
		t.Fatal(err)
	}
	want := []Segment{
		{StartMS: 116_000, EndMS: 117_000, Text: "Ready?"},
		{StartMS: 119_000, EndMS: 120_000, Text: "Yes."},
		{StartMS: 125_000, EndMS: 126_000, Text: "Yes."},
	}
	if got.Text != "Ready? Yes. Yes." || !slices.Equal(got.Segments, want) {
		t.Errorf("只应去掉重叠处重复识别的那句，实际 %+v", got)
	}
}

// 两片在 118～122 秒重叠。第一片把 Yes. 识别在原录音的 119～120 秒。
func TestMerge_TimestampDrift(t *testing.T) {
	yes := Segment{StartMS: 119_000, EndMS: 120_000, Text: "Yes."}
	first := Part{
		Index: 0, StartMS: 0, EndMS: 122_000,
		Result: Result{Text: "Yes.", Segments: []Segment{yes}},
	}

	// 第二片从第 118 秒开始，第一句使用片内时间，后面还有一句完整的 Next.
	merge := func(t *testing.T, opening Segment) Result {
		t.Helper()
		second := Part{
			Index: 1, StartMS: 118_000, EndMS: 240_000,
			Result: Result{
				Text: opening.Text + " Next.",
				Segments: []Segment{
					opening,
					{StartMS: 7_000, EndMS: 8_000, Text: "Next."},
				},
			},
		}
		got, err := Merge([]Part{first, second})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	next := Segment{StartMS: 125_000, EndMS: 126_000, Text: "Next."}
	t.Run("同一句开始晚了120毫秒且结束早了80毫秒", func(t *testing.T) {
		got := merge(t, Segment{StartMS: 1_120, EndMS: 1_920, Text: "Yes."})
		if got.Text != "Yes. Next." || !slices.Equal(got.Segments, []Segment{yes, next}) {
			t.Errorf("同一句应只保留第一片的时间戳，实际 %+v", got)
		}
	})

	t.Run("时间交并比恰好为60%时去重", func(t *testing.T) {
		// 两句都长 1 秒，错开 250 毫秒，交集 750 毫秒，并集 1250 毫秒。
		got := merge(t, Segment{StartMS: 1_250, EndMS: 2_250, Text: "Yes."})
		if got.Text != "Yes. Next." || !slices.Equal(got.Segments, []Segment{yes, next}) {
			t.Errorf("达到去重阈值时应只保留第一句，实际 %+v", got)
		}
	})

	t.Run("时间交并比略低于60%时保留两句", func(t *testing.T) {
		got := merge(t, Segment{StartMS: 1_251, EndMS: 2_251, Text: "Yes."})
		later := Segment{StartMS: 119_251, EndMS: 120_251, Text: "Yes."}
		if got.Text != "Yes. Yes. Next." || !slices.Equal(got.Segments, []Segment{yes, later, next}) {
			t.Errorf("时间重合不足时不应删除字幕，实际 %+v", got)
		}
	})

	t.Run("重叠区内又说了一次相同的话", func(t *testing.T) {
		got := merge(t, Segment{StartMS: 2_300, EndMS: 3_300, Text: "Yes."})
		repeat := Segment{StartMS: 120_300, EndMS: 121_300, Text: "Yes."}
		if got.Text != "Yes. Yes. Next." || !slices.Equal(got.Segments, []Segment{yes, repeat, next}) {
			t.Errorf("两次说话的时间没有重叠，应保留两句，实际 %+v", got)
		}
	})

	t.Run("时间接近但文字不同", func(t *testing.T) {
		got := merge(t, Segment{StartMS: 1_120, EndMS: 1_920, Text: "No."})
		no := Segment{StartMS: 119_120, EndMS: 119_920, Text: "No."}
		if got.Text != "Yes. No. Next." || !slices.Equal(got.Segments, []Segment{yes, no, next}) {
			t.Errorf("不能只凭时间接近删掉不同的话，实际 %+v", got)
		}
	})
}

func TestMerge_InvalidParts(t *testing.T) {
	first := Part{Index: 0, StartMS: 0, EndMS: 1_000}
	for name, parts := range map[string][]Part{
		"没有切片":   nil,
		"重复编号":   {first, first},
		"缺少中间一片": {first, {Index: 2, StartMS: 2_000, EndMS: 3_000}},
		"时间范围倒置": {{Index: 0, StartMS: 1_000, EndMS: 500}},
	} {
		if _, err := Merge(parts); err == nil {
			t.Errorf("%s 时不应生成转写稿", name)
		}
	}
}
