//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"io"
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

// Scenario: 上传文件并确认完成后，下载内容和上传时完全一致
func TestUploadAndDownload(t *testing.T) {
	client := &http.Client{Timeout: 5 * time.Second}
	_, token := signupAndLogin(t, client)
	content := []byte("not really an mp3")
	fileID := uploadAndConfirm(t, client, token, "talk.mp3", content)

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
	var status string
	for _, file := range result.Files {
		if file.FileID == fileID {
			status = file.Status
			break
		}
	}
	if status != "ready" {
		t.Fatalf("文件 %s 在列表中的状态是 %q，期望 ready", fileID, status)
	}

	// Then: 下载回来的内容和上传时一样
	data := downloadFile(t, client, token, fileID)
	if !bytes.Equal(data, content) {
		t.Errorf("下载内容是 %q，期望 %q", data, content)
	}
}

// Scenario: 文件所有者可以下载，另一个用户用同一个文件 ID 请求会收到 404
func TestOtherUserCannotDownloadFile(t *testing.T) {
	client := &http.Client{Timeout: 5 * time.Second}
	_, ownerToken := signupAndLogin(t, client)
	_, otherToken := signupAndLogin(t, client)

	// Given: 用户 A 上传文件，并能下载它
	content := []byte("file owned by user A")
	fileID := uploadAndConfirm(t, client, ownerToken, "owned.txt", content)
	if data := downloadFile(t, client, ownerToken, fileID); !bytes.Equal(data, content) {
		t.Fatal("用户 A 下载的内容和上传时不一致")
	}

	// When: 用户 B 请求同一个文件的下载地址
	req, err := http.NewRequest(http.MethodGet, api+"/download/"+fileID, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+otherToken)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	// Then: API 对用户 B 返回 404
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("用户 B 请求下载地址得到 %d，期望 404", resp.StatusCode)
	}
}

// downloadFile 向 API 申请下载地址，再从 MinIO 读取文件内容。
func downloadFile(t *testing.T, client *http.Client, token, fileID string) []byte {
	t.Helper()
	downloadReq, err := http.NewRequest(http.MethodGet, api+"/download/"+fileID, nil)
	if err != nil {
		t.Fatal(err)
	}
	downloadReq.Header.Set("Authorization", "Bearer "+token)
	download, err := client.Do(downloadReq)
	if err != nil {
		t.Fatal(err)
	}
	defer download.Body.Close()
	if download.StatusCode != http.StatusOK {
		t.Fatalf("申请下载地址失败，状态码 %d", download.StatusCode)
	}
	var link struct {
		DownloadURL string `json:"download_url"`
	}
	if err := json.NewDecoder(download.Body).Decode(&link); err != nil {
		t.Fatal(err)
	}

	getReq := minioRequest(t, http.MethodGet, link.DownloadURL, nil)
	file, err := client.Do(getReq)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Body.Close()
	if file.StatusCode != http.StatusOK {
		t.Fatalf("下载文件失败，状态码 %d", file.StatusCode)
	}
	data, err := io.ReadAll(file.Body)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// uploadAndConfirm 申请上传地址、直传内容、确认上传，返回文件 ID。
func uploadAndConfirm(t *testing.T, client *http.Client, token, filename string, content []byte) string {
	t.Helper()
	fileID, uploadURL := requestUpload(t, client, token, filename)

	// 把文件内容直接传到 MinIO
	putReq := minioRequest(t, http.MethodPut, uploadURL, bytes.NewReader(content))
	resp, err := client.Do(putReq)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		t.Fatalf("上传到存储失败，状态码 %d", resp.StatusCode)
	}

	// 文件传到存储后，通知 API 上传完成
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
	return fileID
}

// minioRequest 从宿主机连接 MinIO，保留签名所用的 Host。
func minioRequest(t *testing.T, method, signedURL string, body io.Reader) *http.Request {
	t.Helper()
	u, err := url.Parse(signedURL)
	if err != nil || u.Hostname() != "minio" || u.Port() == "" {
		t.Fatalf("%s 的预签名地址无效，期望指向 minio 容器", method)
	}
	signedHost := u.Host
	u.Host = envOr("VOX_E2E_MINIO_ADDR", "127.0.0.1:9000")
	req, err := http.NewRequest(method, u.String(), body)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = signedHost
	return req
}
