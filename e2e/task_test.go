//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"testing"
	"time"
)

// Scenario: 用户上传音频后，可以创建转写任务并查到它
func TestCreateTranscriptionTask(t *testing.T) {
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
	getReq, err := http.NewRequest(http.MethodGet, api+"/tasks/"+result.TaskID, nil)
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
		Task struct {
			TaskID      string `json:"task_id"`
			InputFileID string `json:"input_file_id"`
			Type        string `json:"type"`
		} `json:"task"`
	}
	if err := json.NewDecoder(found.Body).Decode(&response); err != nil {
		t.Fatal(err)
	}
	if response.Task.TaskID != result.TaskID {
		t.Errorf("查到的任务 ID 是 %q，期望 %q", response.Task.TaskID, result.TaskID)
	}
	if response.Task.InputFileID != fileID {
		t.Errorf("任务使用的文件 ID 是 %q，期望 %q", response.Task.InputFileID, fileID)
	}
	if response.Task.Type != "transcribe" {
		t.Errorf("任务类型是 %q，期望 transcribe", response.Task.Type)
	}
}
