package normalizer

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// 给它一个 mp3（44.1k、立体声）→ 得到 16k 单声道的 wav
func TestNormalize_Mp3ToWhisperWav(t *testing.T) {
	// ---- 准备：给它一个 mp3 ----
	src := makeMedia(t, "song.mp3",
		"-f", "lavfi", "-i", "sine=duration=2", "-ar", "44100", "-ac", "2")

	// ---- 执行 ----
	dst, err := New().Normalize(context.Background(), src)
	if err != nil {
		t.Fatalf("出错了: %v", err)
	}

	// ---- 检查：得到 16k 单声道 wav ----
	got := probe(t, dst)
	want := "pcm_s16le,16000,1"
	if got != want {
		t.Errorf("得到 %s, 想要 %s", got, want)
	}
}

// makeMedia 用 ffmpeg 在临时目录里造一个测试文件，返回它的路径
func makeMedia(t *testing.T, name string, args ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	full := append([]string{"-loglevel", "error"}, args...)
	full = append(full, path)
	out, err := exec.Command("ffmpeg", full...).CombinedOutput()
	if err != nil {
		t.Fatalf("造测试文件失败: %v\n%s", err, out)
	}
	return path
}

// probe 读出文件格式，例如 "pcm_s16le,16000,1"（编码,采样率,声道数）
func probe(t *testing.T, path string) string {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "error",
		"-show_entries", "stream=codec_name,sample_rate,channels",
		"-of", "csv=p=0", path).CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe 失败: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}
