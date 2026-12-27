package normalizer

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"testing"
	"time"
)

// 已转码的音频每 2 分钟切一片，按原顺序拼回后应逐采样点一致。
func TestSplit(t *testing.T) {
	for _, tc := range []struct {
		name        string
		seconds     int
		wantSeconds []int
	}{
		{"整除时没有多余空片", 600, []int{120, 120, 120, 120, 120}},
		{"末尾不足一片也保留", 245, []int{120, 120, 5}},
		{"短于两分钟只返回一片", 30, []int{30}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 固定种子的噪声让各片内容不同，可以发现顺序颠倒或重复。
			src := makeMedia(t, "input.wav", "-f", "lavfi", "-i",
				fmt.Sprintf("anoisesrc=sample_rate=16000:duration=%d:seed=42", tc.seconds))
			original := readPCM(t, src)
			format := probe(t, src)

			parts, err := New().Split(context.Background(), src, 2*time.Minute, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if len(parts) != len(tc.wantSeconds) {
				t.Fatalf("得到 %d 片，期望 %d 片", len(parts), len(tc.wantSeconds))
			}

			const bytesPerSecond = 16000 * 2 // 16 kHz、单声道、每个采样点 16 位
			var joined []byte
			for i, path := range parts {
				if got := probe(t, path); got != format {
					t.Errorf("第 %d 片格式为 %s，期望 %s", i+1, got, format)
				}
				pcm := readPCM(t, path)
				if len(pcm) != tc.wantSeconds[i]*bytesPerSecond {
					t.Errorf("第 %d 片有 %d 个采样点，期望时长 %d 秒", i+1, len(pcm)/2, tc.wantSeconds[i])
				}
				joined = append(joined, pcm...)
			}
			if !bytes.Equal(joined, original) {
				t.Error("按返回顺序拼接后的音频与原音频不一致")
			}
		})
	}
}

// 只比较音频内容，忽略每个 WAV 文件各自的文件头。
func readPCM(t *testing.T, path string) []byte {
	t.Helper()
	pcm, err := exec.Command("ffmpeg", "-v", "error", "-i", path, "-f", "s16le", "-").Output()
	if err != nil {
		t.Fatalf("读取 %s 失败: %v", path, err)
	}
	return pcm
}
