//go:build e2e && loadtest

package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 单用户依次提交长音频，避免上一条任务的排队时间影响下一条。
func TestLongAudioBaseline(t *testing.T) {
	client := &http.Client{Timeout: 30 * time.Second}
	_, token := signupAndLogin(t, client)
	for _, minutes := range []int{1, 5, 10} {
		t.Run(fmt.Sprintf("%dm", minutes), func(t *testing.T) {
			name := fmt.Sprintf("jfk-%dm.mp3", minutes)
			audio, err := os.ReadFile(filepath.Join("..", "data", "e2e", "long-audio", name))
			if err != nil {
				t.Fatalf("请按 BENCHMARK_GUIDE.md 准备长音频：%v", err)
			}
			fileID := uploadAndConfirm(t, client, token, name, audio)
			started := time.Now()
			taskID := createTranscriptionTask(t, client, token, fileID)
			t.Logf("LONG_SAMPLE minutes=%d task=%s", minutes, taskID)

			task := getTask(t, client, token, taskID)
			task = waitForTranscription(t, client, token, task, started, 10*time.Minute)
			if task.InputFileID != fileID || task.Stage != "transcribe-long" {
				t.Fatalf("转写任务与预期不符，输入文件 %s，阶段 %s", task.InputFileID, task.Stage)
			}

			// 检查短语和末段时间戳，避免只转写了开头也通过。
			data := downloadFile(t, client, token, task.OutputFileID)
			var result struct {
				Text     string `json:"text"`
				Segments []struct {
					EndMS int64 `json:"end_ms"`
				} `json:"segments"`
			}
			if err := json.Unmarshal(data, &result); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(strings.ToLower(result.Text), "your country") || len(result.Segments) == 0 {
				t.Fatal("转写结果缺少预期短语或时间戳")
			}
			lastEnd := time.Duration(result.Segments[len(result.Segments)-1].EndMS) * time.Millisecond
			duration := time.Duration(minutes) * time.Minute
			if lastEnd <= duration-12*time.Second {
				t.Fatalf("末段结束于 %s，未覆盖最后一个 12 秒片段", lastEnd)
			}
			t.Logf("音频时长 %s，末段结束于 %s", duration, lastEnd)
		})
	}
}
