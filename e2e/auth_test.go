//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"
)

// 先启动 API 和用户数据库，再运行 go test -tags e2e -count=1 -v ./e2e
// Scenario: 新用户注册后，能用同一组邮箱和密码登录
func TestSignupAndLogin(t *testing.T) {
	const api = "http://127.0.0.1:8081/api/v1"
	client := &http.Client{Timeout: 5 * time.Second}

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
}
