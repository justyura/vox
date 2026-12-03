package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/justyura/vox/01_apiService/internal/meta"
	"github.com/justyura/vox/01_apiService/internal/model"
)

const testSecret = "test-secret"

// 一个用户的完整流程：注册 → 登录（先输错，再输对）→ 带 token 问"我是谁"
func TestAccount_SignupLoginWhoami(t *testing.T) {
	r := newRouter(newFakeStore())

	// ---- 1. 注册 → 200，有 token ----
	rec := do(r, "POST", "/api/v1/signup", form("email", "a@b.com", "password", "secret123"), "")
	if rec.Code != 200 {
		t.Fatalf("注册: 状态码 %d, 想要 200, 返回 %s", rec.Code, rec.Body)
	}
	if readToken(t, rec) == "" {
		t.Fatalf("注册: 返回里没有 token: %s", rec.Body)
	}

	// ---- 2. 登录输错密码 → 401 ----
	rec = do(r, "POST", "/api/v1/login", form("email", "a@b.com", "password", "wrong"), "")
	if rec.Code != 401 {
		t.Fatalf("密码错误: 状态码 %d, 想要 401, 返回 %s", rec.Code, rec.Body)
	}

	// ---- 3. 登录输对密码 → 200，有 token ----
	rec = do(r, "POST", "/api/v1/login", form("email", "a@b.com", "password", "secret123"), "")
	if rec.Code != 200 {
		t.Fatalf("登录: 状态码 %d, 想要 200, 返回 %s", rec.Code, rec.Body)
	}
	token := readToken(t, rec)
	if token == "" {
		t.Fatalf("登录: 返回里没有 token: %s", rec.Body)
	}

	// ---- 4. 带着 token 问"我是谁" → 200，是 a@b.com ----
	rec = do(r, "GET", "/api/v1/whoami", nil, token)
	if rec.Code != 200 {
		t.Fatalf("whoami: 状态码 %d, 想要 200, 返回 %s", rec.Code, rec.Body)
	}
	var who struct {
		Email string `json:"email"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &who); err != nil {
		t.Fatalf("whoami 返回的不是 JSON: %v", err)
	}
	if who.Email != "a@b.com" {
		t.Errorf("whoami: email 得到 %s, 想要 a@b.com", who.Email)
	}
}

// 邮箱不区分大小写：A@B.com 注册，a@b.com 能登录，也不能再注册一次
func TestAccount_EmailIgnoresCase(t *testing.T) {
	r := newRouter(newFakeStore())

	// ---- 1. 用大写邮箱注册 → 200 ----
	rec := do(r, "POST", "/api/v1/signup", form("email", "A@B.com", "password", "secret123"), "")
	if rec.Code != 200 {
		t.Fatalf("注册: 状态码 %d, 想要 200, 返回 %s", rec.Code, rec.Body)
	}

	// ---- 2. 用小写邮箱登录 → 200，是同一个人 ----
	rec = do(r, "POST", "/api/v1/login", form("email", "a@b.com", "password", "secret123"), "")
	if rec.Code != 200 {
		t.Errorf("小写登录: 状态码 %d, 想要 200, 返回 %s", rec.Code, rec.Body)
	}

	// ---- 3. 用小写邮箱再注册 → 409，已经存在 ----
	rec = do(r, "POST", "/api/v1/signup", form("email", "a@b.com", "password", "other"), "")
	if rec.Code != 409 {
		t.Errorf("小写再注册: 状态码 %d, 想要 409, 返回 %s", rec.Code, rec.Body)
	}
}

// ---------- 工具 ----------

// fakeStore：用 map 代替 postgres，key 是邮箱
type fakeStore struct {
	users map[string]*model.User
}

func newFakeStore() *fakeStore {
	return &fakeStore{users: map[string]*model.User{}}
}

func (s *fakeStore) CreateUser(ctx context.Context, u *model.User) error {
	if _, ok := s.users[u.Email]; ok {
		return meta.ErrUserExists
	}
	s.users[u.Email] = u
	return nil
}

// 和 postgres 版本一样：找不到时返回 nil, nil
func (s *fakeStore) GetUserByEmail(ctx context.Context, email string) (*model.User, error) {
	return s.users[email], nil
}

// newRouter 照着 cmd/main.go 接上账号相关的路由
func newRouter(store meta.Store) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api/v1")
	api.POST("/signup", SignUp(store, testSecret))
	api.POST("/login", Login(store, testSecret))

	authorized := api.Group("/")
	authorized.Use(Auth(testSecret))
	authorized.GET("/whoami", Whoami())
	return r
}

// form 把 "k1", "v1", "k2", "v2" 拼成表单内容
func form(kv ...string) *strings.Reader {
	v := url.Values{}
	for i := 0; i < len(kv); i += 2 {
		v.Set(kv[i], kv[i+1])
	}
	return strings.NewReader(v.Encode())
}

// do 发一个请求，返回录下来的响应。token 不为空时带上 Authorization 头
func do(r *gin.Engine, method, path string, body *strings.Reader, token string) *httptest.ResponseRecorder {
	var req *http.Request
	if body == nil {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, body)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

// readToken 从返回的 JSON 里取出 token
func readToken(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var resp struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("返回的不是 JSON: %v, 内容 %s", err, rec.Body)
	}
	return resp.Token
}
