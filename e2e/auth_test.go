//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
)

// 跑整套测试前，启动 api、file、task、transcoder、worker 及其依赖，使用本地 MinIO。
// 等 worker 日志出现 worker ready，再运行 go test -tags e2e -count=1 -v ./e2e。
var api = envOr("VOX_E2E_API_URL", "http://127.0.0.1:8081/api/v1")

func envOr(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

// signupAndLogin 给每个测试注册一个独立账号，返回邮箱和登录 token。
func signupAndLogin(t *testing.T, client *http.Client) (email, token string) {
	t.Helper()

	// Given: 每次用新邮箱，避免重复注册
	form := url.Values{}
	form.Set("email", uuid.NewString()+"@example.com")
	form.Set("password", uuid.NewString())

	// When: 注册
	signup, err := client.PostForm(api+"/signup", form)
	if err != nil {
		t.Fatal(err)
	}
	defer signup.Body.Close()
	if signup.StatusCode != http.StatusOK {
		t.Fatalf("注册失败，状态码 %d", signup.StatusCode)
	}

	// When: 用刚注册的账号登录
	login, err := client.PostForm(api+"/login", form)
	if err != nil {
		t.Fatal(err)
	}
	defer login.Body.Close()
	if login.StatusCode != http.StatusOK {
		t.Fatalf("登录失败，状态码 %d", login.StatusCode)
	}

	// Then: 登录成功后拿到 token
	var result struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(login.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	if result.Token == "" {
		t.Fatal("登录成功，但没有返回 token")
	}

	return form.Get("email"), result.Token
}

// Scenario: 新用户注册并登录后，能用登录返回的 token 查到自己的邮箱
func TestSignupAndLogin(t *testing.T) {
	client := &http.Client{Timeout: 5 * time.Second}
	email, token := signupAndLogin(t, client)

	// When: 请求当前用户的信息
	who := getWithToken(t, client, token, "/whoami")
	defer who.Body.Close()
	if who.StatusCode != http.StatusOK {
		t.Fatalf("查询当前用户失败，状态码 %d", who.StatusCode)
	}

	// Then: 返回的邮箱和注册时一致
	var user struct {
		Email string `json:"email"`
	}
	if err := json.NewDecoder(who.Body).Decode(&user); err != nil {
		t.Fatal(err)
	}
	if user.Email != email {
		t.Errorf("当前用户邮箱是 %s，期望 %s", user.Email, email)
	}
}

// Scenario: 不带 token 查询当前用户，服务器应拒绝请求
func TestWhoamiWithoutToken(t *testing.T) {
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(api + "/whoami")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("不带 token 请求 /whoami，得到 %d，期望 401", resp.StatusCode)
	}
}

func getWithToken(t *testing.T, client *http.Client, token, path string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, api+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}
