package auth

import "testing"

const testSecret = "test-secret"

// Feature: 密码 — 注册时存哈希，登录时拿用户输入的密码去比对

// Scenario: 输入的密码正确
func TestCheckPassword_Right(t *testing.T) {
	// Given: 注册时把 secret123 存成了哈希
	hash, err := HashPassword("secret123")
	if err != nil {
		t.Fatalf("哈希出错: %v", err)
	}

	// When: 登录时输入 secret123
	got := CheckPassword(hash, "secret123")

	// Then: 对得上
	if got != true {
		t.Errorf("密码正确，得到 %v, 想要 true", got)
	}
}

// Scenario: 输入的密码错误
func TestCheckPassword_Wrong(t *testing.T) {
	// Given: 注册时把 secret123 存成了哈希
	hash, err := HashPassword("secret123")
	if err != nil {
		t.Fatalf("哈希出错: %v", err)
	}

	// When: 登录时输入了别的密码
	got := CheckPassword(hash, "ThisIsWrongPassword")

	// Then: 对不上
	if got != false {
		t.Errorf("密码错误，得到 %v, 想要 false", got)
	}
}

// Feature: token — 登录后发给用户的通行证，里面记着用户是谁

// Scenario: token 签进去什么，读出来就是什么
func TestJWT(t *testing.T) {
	// Given: 用 u-1、a@b.com 签了一张 token
	token, err := CreateJWT("u-1", "a@b.com", testSecret)
	if err != nil {
		t.Fatalf("签 token 出错: %v", err)
	}

	// When: 把这张 token 读回来
	userid, email, err := ValidateJWT(token, testSecret)
	if err != nil {
		t.Fatalf("读 token 出错: %v", err)
	}

	// Then: 还是 u-1、a@b.com
	if userid != "u-1" {
		t.Errorf("userid 得到 %s, 想要 u-1", userid)
	}
	if email != "a@b.com" {
		t.Errorf("email 得到 %s, 想要 a@b.com", email)
	}
}
