package auth

import "testing"

const testSecret = "test-secret"

// 给它哈希 + 原来的密码 → 得到 true
func TestCheckPassword_RightPassword(t *testing.T) {
	// ---- 准备：注册时把密码变成哈希 ----
	hash, err := HashPassword("secret123")
	if err != nil {
		t.Fatalf("哈希出错: %v", err)
	}

	// ---- 执行：登录时用同一个密码去对 ----
	got := CheckPassword(hash, "secret123")

	// ---- 检查 ----
	if got != true {
		t.Errorf("密码正确，得到 %v, 想要 true", got)
	}
}

// 给它哈希 + 别的密码 → 得到 false
func TestCheckPassword_WrongPassword(t *testing.T) {
	// ---- 准备 ----
	hash, err := HashPassword("secret123")
	if err != nil {
		t.Fatalf("哈希出错: %v", err)
	}

	// ---- 执行：登录时输错了 ----
	got := CheckPassword(hash, "ThisIsWrongPassword")

	// ---- 检查 ----
	if got != false {
		t.Errorf("密码错误，得到 %v, 想要 false", got)
	}
}

// 用 u-1、a@b.com 签一张 token → 读回来还是 u-1、a@b.com
func TestJWT_RoundTrip(t *testing.T) {
	// ---- 准备：签一张通行证 ----
	token, err := CreateJWT("u-1", "a@b.com", testSecret)
	if err != nil {
		t.Fatalf("签 token 出错: %v", err)
	}

	// ---- 执行：把通行证读回来 ----
	userid, email, err := ValidateJWT(token, testSecret)
	if err != nil {
		t.Fatalf("读 token 出错: %v", err)
	}

	// ---- 检查：和签进去的一模一样 ----
	if userid != "u-1" {
		t.Errorf("userid 得到 %s, 想要 u-1", userid)
	}
	if email != "a@b.com" {
		t.Errorf("email 得到 %s, 想要 a@b.com", email)
	}
}
