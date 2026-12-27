package normalizer

import (
	"context"
	"testing"
	"time"
)

// 目标每 120 秒切一片，在前后 10 秒内寻找停顿。
func TestFindSplitPoints(t *testing.T) {
	for _, tc := range []struct {
		name        string
		silence     string
		wantAt      time.Duration
		wantOverlap bool
	}{
		{"取静音中点", "between(t,117.2,118)", 117600 * time.Millisecond, false},
		{"多个停顿选最近的", "between(t,112,114)+between(t,121,122)", 121500 * time.Millisecond, false},
		{"忽略过短的停顿", "between(t,119.9,120)+between(t,124,125)", 124500 * time.Millisecond, false},
		{"连续发声时需要重叠", "0", 120 * time.Second, true},
		{"忽略搜索范围外的停顿", "between(t,105,107)+between(t,133,135)", 120 * time.Second, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 用连续音模拟发声，表达式为真时静音。总长 180 秒，只需一个切点。
			src := makeMedia(t, "input.wav", "-f", "lavfi", "-i",
				"aevalsrc='if("+tc.silence+",0,0.5*sin(2*PI*440*t))':s=16000:d=180")

			points, err := New().FindSplitPoints(context.Background(), src, 2*time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			if len(points) != 1 {
				t.Fatalf("得到 %d 个切点，期望 1 个", len(points))
			}
			point := points[0]
			// 静音检测可能把波形过零附近的几个采样点也算入静音。
			if delta := point.At - tc.wantAt; delta < -time.Millisecond || delta > time.Millisecond {
				t.Errorf("切点为 %s，期望 %s", point.At, tc.wantAt)
			}
			if point.NeedsOverlap != tc.wantOverlap {
				t.Errorf("需要重叠为 %t，期望 %t", point.NeedsOverlap, tc.wantOverlap)
			}
		})
	}
}

func TestFindSplitPointsMultiple(t *testing.T) {
	// 第一个切点提前 8 秒，第二个仍应在 240 秒附近寻找停顿。
	src := makeMedia(t, "input.wav", "-f", "lavfi", "-i",
		"aevalsrc='if(between(t,111,113)+gte(t,244),0,0.5*sin(2*PI*440*t))':s=16000:d=246")
	points, err := New().FindSplitPoints(context.Background(), src, 2*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	want := []time.Duration{112 * time.Second, 245 * time.Second}
	if len(points) != len(want) {
		t.Fatalf("得到 %d 个切点，期望 %d 个", len(points), len(want))
	}
	for i, at := range want {
		if points[i].NeedsOverlap || (points[i].At-at).Abs() > time.Millisecond {
			t.Errorf("第 %d 个切点为 %+v，期望在 %s 切开且无需重叠", i+1, points[i], at)
		}
	}
}

func TestFindSplitPointsShortAudio(t *testing.T) {
	src := makeMedia(t, "short.wav", "-f", "lavfi", "-i", "sine=sample_rate=16000:duration=115")
	points, err := New().FindSplitPoints(context.Background(), src, 2*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(points) != 0 {
		t.Fatalf("音频不足两分钟，期望不切分，得到 %d 个切点", len(points))
	}
}
