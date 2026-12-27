//go:build e2e

package e2e

import (
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Scenario: 登录后申请上传文件，拿到文件 ID 和上传地址
func TestRequestUpload(t *testing.T) {
	client := &http.Client{Timeout: 5 * time.Second}
	_, token := signupAndLogin(t, client)

	fileID, uploadURL := requestUpload(t, client, token, "talk.mp3")

	if fileID == "" {
		t.Error("没有返回文件 ID")
	}
	u, err := url.Parse(uploadURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		t.Error("没有返回有效的上传地址")
	}
}

// requestUpload 用登录 token 申请上传文件名，返回文件 ID 和上传地址。
func requestUpload(t *testing.T, client *http.Client, token, filename string) (fileID, uploadURL string) {
	t.Helper()

	form := url.Values{}
	form.Set("filename", filename)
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

	var result struct {
		FileID    string `json:"file_id"`
		UploadURL string `json:"upload_url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	return result.FileID, result.UploadURL
}

// Scenario: 上传文件并确认完成后，文件列表显示 ready
func TestUploadAndConfirm(t *testing.T) {
	client := &http.Client{Timeout: 5 * time.Second}
	_, token := signupAndLogin(t, client)
	fileID, uploadURL := requestUpload(t, client, token, "talk.mp3")

	// When: 把文件内容直接传到上传地址，不经过 API
	u, err := url.Parse(uploadURL)
	if err != nil {
		t.Fatal(err)
	}
	// MinIO 签发的地址里主机名是容器名，宿主机解析不了；
	// 只替换连接的地址，Host 头保持原样，否则签名对不上。
	host, _, err := net.SplitHostPort(u.Host)
	if err != nil || host != "minio" {
		t.Fatalf("上传地址是 %s，期望指向 minio 容器", uploadURL)
	}
	u.Host = net.JoinHostPort("127.0.0.1", "9000")
	const content = "not really an mp3"
	req, err := http.NewRequest(http.MethodPut, u.String(), strings.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "minio:9000"
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		t.Fatalf("上传到存储失败，状态码 %d", resp.StatusCode)
	}

	// When: 文件传到存储后，通知 API 上传完成
	confirmReq, err := http.NewRequest(http.MethodPost, api+"/files/"+fileID+"/complete", nil)
	if err != nil {
		t.Fatal(err)
	}
	confirmReq.Header.Set("Authorization", "Bearer "+token)
	confirmed, err := client.Do(confirmReq)
	if err != nil {
		t.Fatal(err)
	}
	defer confirmed.Body.Close()
	if confirmed.StatusCode != http.StatusOK {
		t.Fatalf("确认上传失败，状态码 %d", confirmed.StatusCode)
	}
	var confirmation struct {
		Size int64 `json:"size"`
	}
	if err := json.NewDecoder(confirmed.Body).Decode(&confirmation); err != nil {
		t.Fatal(err)
	}
	if confirmation.Size != int64(len(content)) {
		t.Errorf("确认返回的大小是 %d 字节，期望 %d", confirmation.Size, len(content))
	}

	// Then: 文件列表中，这个文件的状态是 ready
	listReq, err := http.NewRequest(http.MethodGet, api+"/listfiles", nil)
	if err != nil {
		t.Fatal(err)
	}
	listReq.Header.Set("Authorization", "Bearer "+token)
	list, err := client.Do(listReq)
	if err != nil {
		t.Fatal(err)
	}
	defer list.Body.Close()
	if list.StatusCode != http.StatusOK {
		t.Fatalf("查询文件列表失败，状态码 %d", list.StatusCode)
	}
	var result struct {
		Files []struct {
			FileID string `json:"file_id"`
			Status string `json:"status"`
		} `json:"files"`
	}
	if err := json.NewDecoder(list.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	for _, file := range result.Files {
		if file.FileID == fileID {
			if file.Status != "ready" {
				t.Errorf("文件状态是 %q，期望 ready", file.Status)
			}
			return
		}
	}
	t.Fatalf("文件列表中找不到文件 %s", fileID)
}
