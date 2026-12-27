//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// Scenario: 用户上传音频并创建任务后，可以下载正确的转写结果
func TestTranscriptionCompletes(t *testing.T) {
	// Given: 登录并上传一段音频
	client := &http.Client{Timeout: 5 * time.Second}
	_, token := signupAndLogin(t, client)
	content, err := os.ReadFile("testdata/jfk.mp3")
	if err != nil {
		t.Fatal(err)
	}
	fileID := uploadAndConfirm(t, client, token, "jfk.mp3", content)

	// When: 为这个文件创建转写任务
	payload, err := json.Marshal(map[string]string{
		"input_file_id": fileID,
		"type":          "transcribe",
	})
	if err != nil {
		t.Fatal(err)
	}
	createReq, err := http.NewRequest(http.MethodPost, api+"/tasks", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	createReq.Header.Set("Content-Type", "application/json")
	createReq.Header.Set("Authorization", "Bearer "+token)
	created, err := client.Do(createReq)
	if err != nil {
		t.Fatal(err)
	}
	defer created.Body.Close()
	if created.StatusCode != http.StatusOK {
		t.Fatalf("创建转写任务失败，状态码 %d", created.StatusCode)
	}
	var result struct {
		TaskID string `json:"task_id"`
	}
	if err := json.NewDecoder(created.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	if result.TaskID == "" {
		t.Fatal("创建任务后没有返回任务 ID")
	}

	// Then: 用任务 ID 能查到任务，任务绑定的是刚上传的文件
	started := time.Now()
	task := getTask(t, client, token, result.TaskID)
	if task.TaskID != result.TaskID {
		t.Fatalf("查到的任务 ID 是 %q，期望 %q", task.TaskID, result.TaskID)
	}
	if task.InputFileID != fileID {
		t.Fatalf("任务使用的文件 ID 是 %q，期望 %q", task.InputFileID, fileID)
	}
	if task.Type != "transcribe" {
		t.Fatalf("任务类型是 %q，期望 transcribe", task.Type)
	}

	// 每秒查一次，等转码和转写都完成
	const timeout = 90 * time.Second
	for task.Status != "completed" {
		if task.Status == "failed" {
			t.Fatalf("任务在 %q 阶段失败", task.Stage)
		}
		if time.Since(started) >= timeout {
			t.Fatalf("等待 %s 后任务仍是 %q，阶段是 %q", timeout, task.Status, task.Stage)
		}
		time.Sleep(time.Second)
		task = getTask(t, client, token, result.TaskID)
	}
	if task.OutputFileID == "" {
		t.Fatal("转写完成，但没有返回结果文件 ID")
	}
	t.Logf("转写完成，用时 %s", time.Since(started).Round(time.Millisecond))

	// Then: 下载结果，检查文字里有演讲中的一句短语
	data := downloadFile(t, client, token, task.OutputFileID)
	var transcript struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(data, &transcript); err != nil {
		t.Fatalf("无法读取转写结果的 JSON，%v", err)
	}
	const expectedPhrase = "your country"
	if !strings.Contains(strings.ToLower(transcript.Text), expectedPhrase) {
		t.Errorf("转写结果应包含 %q，实际是 %q", expectedPhrase, transcript.Text)
	}
}

type taskInfo struct {
	TaskID       string `json:"task_id"`
	InputFileID  string `json:"input_file_id"`
	OutputFileID string `json:"output_file_id"`
	Type         string `json:"type"`
	Status       string `json:"status"`
	Stage        string `json:"stage"`
}

func getTask(t *testing.T, client *http.Client, token, taskID string) taskInfo {
	t.Helper()
	getReq, err := http.NewRequest(http.MethodGet, api+"/tasks/"+taskID, nil)
	if err != nil {
		t.Fatal(err)
	}
	getReq.Header.Set("Authorization", "Bearer "+token)
	found, err := client.Do(getReq)
	if err != nil {
		t.Fatal(err)
	}
	defer found.Body.Close()
	if found.StatusCode != http.StatusOK {
		t.Fatalf("查询转写任务失败，状态码 %d", found.StatusCode)
	}
	var response struct {
		Task taskInfo `json:"task"`
	}
	if err := json.NewDecoder(found.Body).Decode(&response); err != nil {
		t.Fatal(err)
	}
	return response.Task
}
