package normalizer

import (
	"bytes"
	"context"
	"testing"
	"time"
)

func TestSplitAt(t *testing.T) {
	// 每段噪声都不同，能检出切片时长正确但内容错位的情况。
	src := makeMedia(t, "input.wav", "-f", "lavfi", "-i",
		"anoisesrc=sample_rate=16000:duration=15:seed=42")
	original := readPCM(t, src)
	format := probe(t, src)

	// 起止时间均相对于原音频，包含前后保留的重叠部分。
	type span struct{ start, end time.Duration }
	const pause = 3600 * time.Millisecond
	for _, tc := range []struct {
		name   string
		points []SplitPoint
		want   []span
	}{
		{
			name:   "静音处直接切开",
			points: []SplitPoint{{At: pause}},
			want:   []span{{0, pause}, {pause, 15 * time.Second}},
		},
		{
			name:   "连续语音处两侧各保留两秒",
			points: []SplitPoint{{At: 8 * time.Second, NeedsOverlap: true}},
			want:   []span{{0, 10 * time.Second}, {6 * time.Second, 15 * time.Second}},
		},
		{
			name: "多个切点只在需要的位置重叠",
			points: []SplitPoint{
				{At: pause},
				{At: 10 * time.Second, NeedsOverlap: true},
			},
			want: []span{{0, pause}, {pause, 12 * time.Second}, {8 * time.Second, 15 * time.Second}},
		},
		{
			name: "重叠部分不超出音频首尾",
			points: []SplitPoint{
				{At: time.Second, NeedsOverlap: true},
				{At: 14 * time.Second, NeedsOverlap: true},
			},
			want: []span{{0, 3 * time.Second}, {0, 15 * time.Second}, {12 * time.Second, 15 * time.Second}},
		},
		{
			name: "没有切点保留完整音频",
			want: []span{{0, 15 * time.Second}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parts, err := New().SplitAt(context.Background(), src, tc.points, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if len(parts) != len(tc.want) {
				t.Fatalf("得到 %d 片，期望 %d 片", len(parts), len(tc.want))
			}

			const samplePeriod = time.Second / 16000
			var joined []byte
			for i, part := range parts {
				want := tc.want[i]
				if part.Start != want.start || part.End != want.end {
					t.Errorf("第 %d 片时间为 %s–%s，期望 %s–%s", i+1, part.Start, part.End, want.start, want.end)
				}
				if got := probe(t, part.Path); got != format {
					t.Errorf("第 %d 片格式为 %s，期望 %s", i+1, got, format)
				}

				// 16 位单声道，每个采样点占 2 字节。逐片核对，包括重叠区。
				start := int(want.start/samplePeriod) * 2
				end := int(want.end/samplePeriod) * 2
				pcm := readPCM(t, part.Path)
				if !bytes.Equal(pcm, original[start:end]) {
					t.Fatalf("第 %d 片与原音频 %s–%s 的采样数据不一致，得到 %d 字节，期望 %d 字节", i+1, want.start, want.end, len(pcm), end-start)
				}
				overlap := len(joined) - start
				joined = append(joined, pcm[overlap:]...)
			}
			if !bytes.Equal(joined, original) {
				t.Error("去掉重叠部分后无法还原原音频")
			}
		})
	}
}

func TestSplitAtDetectedPoints(t *testing.T) {
	// 第一个目标附近有停顿，第二个目标附近连续发声。
	src := makeMedia(t, "input.wav", "-f", "lavfi", "-i",
		"aevalsrc='if(between(t,10,11),0,0.5*sin(2*PI*440*t))':s=16000:d=30")
	ff := New()
	points, err := ff.FindSplitPoints(context.Background(), src, 12*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	parts, err := ff.SplitAt(context.Background(), src, points, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(parts) != 3 {
		t.Fatalf("得到 %d 片，期望 3 片", len(parts))
	}
	if (parts[0].End-10500*time.Millisecond).Abs() > time.Millisecond || parts[0].End != parts[1].Start {
		t.Errorf("第一处应在静音中点无缝切开，得到 %s 和 %s", parts[0].End, parts[1].Start)
	}
	if parts[1].End != 26*time.Second || parts[2].Start != 22*time.Second {
		t.Errorf("第二处应在 22–26 秒重叠，得到 %s–%s", parts[2].Start, parts[1].End)
	}
}
