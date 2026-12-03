package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

// 给它一段英文 → 得到生词列表，越生僻越靠前
func TestExtract_RarestFirst(t *testing.T) {
	// ---- 准备：一个只有 4 个词的小词典 ----
	dict = map[string]Entry{
		"the":         {Tag: "zk gk", Rank: 1, Translation: "art. 这个"}, // 基础词，不要
		"cat":         {Tag: "zk", Rank: 2000, Translation: "n. 猫"},    // 基础词，不要
		"ubiquitous":  {Rank: 12000, Translation: "a. 无处不在的"},          // 生词
		"serendipity": {Rank: 30000, Translation: "n. 意外发现珍宝的运气"},      // 更生僻的生词
	}
	body := strings.NewReader(`{"text": "The ubiquitous cat. The ubiquitous serendipity."}`)

	// ---- 执行：发一个 POST /v1/extract ----
	req := httptest.NewRequest("POST", "/v1/extract", body)
	rec := httptest.NewRecorder()
	handleExtract(rec, req)

	// ---- 检查：得到两个生词，更生僻的 serendipity 在前 ----
	var resp ExtractResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("返回的不是合法 JSON: %v", err)
	}
	got := resp.Words
	want := []Result{
		{Word: "serendipity", Count: 1, Rank: 30000, Translation: "n. 意外发现珍宝的运气"},
		{Word: "ubiquitous", Count: 2, Rank: 12000, Translation: "a. 无处不在的"},
	}

	if len(got) != len(want) {
		t.Fatalf("得到 %d 个词 %v, 想要 %d 个", len(got), got, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("第 %d 个: 得到 %v, 想要 %v", i+1, got[i], want[i])
		}
	}
}
