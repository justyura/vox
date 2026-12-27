//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Scenario: 登录后申请上传文件，拿到文件 ID 和上传地址
func TestRequestUpload(t *testing.T) {
	// Given: 已登录的用户
	client := &http.Client{Timeout: 5 * time.Second}
	_, token := signupAndLogin(t, client)

	// When: 先把文件名发给 API，文件内容还没传
	form := url.Values{}
	form.Set("filename", "talk.mp3")
	req, err := http.NewRequest(http.MethodPost, api+"/upload", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("申请上传失败，状态码 %d", resp.StatusCode)
	}

	// Then: 拿到文件 ID 和上传地址
	var result struct {
		FileID    string `json:"file_id"`
		UploadURL string `json:"upload_url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	if result.FileID == "" {
		t.Error("没有返回文件 ID")
	}
	u, err := url.Parse(result.UploadURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		t.Error("没有返回有效的上传地址")
	}
}
