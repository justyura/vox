package main

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// Feature: 生词提取 — 从一段英文里挑出用户可能不认识的词

// Scenario: 生词列表里，越生僻的词越靠前
func TestExtract(t *testing.T) {
	// Given: 一个只有 4 个词的小词典，一段英文：ubiquitous 出现 2 次，更生僻的 serendipity 出现 1 次
	dict = map[string]Entry{
		"the":         {Tag: "zk gk", Rank: 1, Translation: "art. 这个"}, // 基础词，不要
		"cat":         {Tag: "zk", Rank: 2000, Translation: "n. 猫"},    // 基础词，不要
		"ubiquitous":  {Rank: 12000, Translation: "a. 无处不在的"},          // 生词
		"serendipity": {Rank: 30000, Translation: "n. 意外发现珍宝的运气"},      // 更生僻的生词
	}
	body := strings.NewReader(`{"text": "The ubiquitous cat. The ubiquitous serendipity."}`)

	// When: 发一个 POST /v1/extract
	req := httptest.NewRequest("POST", "/v1/extract", body)
	rec := httptest.NewRecorder()
	handleExtract(rec, req)

	// Then: 只有两个生词，serendipity 在前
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

// Scenario: 单词带引号，或者后面有 's，也要能认出来
func TestExtract_Quotes(t *testing.T) {
	// Given: 词典里有 serendipity
	dict = map[string]Entry{
		"serendipity": {Rank: 30000, Translation: "n. 意外发现珍宝的运气"},
	}

	// When: 同一个词用三种写法出现
	got := extract("'serendipity' ‘serendipity’ serendipity's")

	// Then: 都算同一个词，出现 3 次
	want := []Result{{Word: "serendipity", Count: 3, Rank: 30000, Translation: "n. 意外发现珍宝的运气"}}
	if !slices.Equal(got, want) {
		t.Errorf("得到 %v, 想要 %v", got, want)
	}
}

// Scenario: 变形的词按原形判断难不难：tried 的原形 try 很简单，不算生词
func TestExtract_BaseForm(t *testing.T) {
	// Given: tried 自己排名很靠后，但原形 try 是基础词
	dict = map[string]Entry{
		"try":   {Tag: "zk", Rank: 300, Translation: "v. 尝试"},
		"tried": {Rank: 9000, Exchange: "0:try/1:p", Translation: "v. 尝试（过去式）"},
	}

	// When: 文章里出现 tried
	got := extract("He tried.")

	// Then: 没有生词
	if len(got) != 0 {
		t.Errorf("得到 %v, 想要没有生词", got)
	}
}

// Scenario: 两个词一样生僻、次数也一样，每次的顺序都相同
func TestExtract_StableOrder(t *testing.T) {
	// Given: 三个排名相同的词
	dict = map[string]Entry{
		"zeal":   {Rank: 8000},
		"abate":  {Rank: 8000},
		"morose": {Rank: 8000},
	}

	// When: 同一段文字提取 50 次
	// Then: 每次都按字母顺序
	want := []Result{{Word: "abate", Count: 1, Rank: 8000}, {Word: "morose", Count: 1, Rank: 8000}, {Word: "zeal", Count: 1, Rank: 8000}}
	for range 50 {
		got := extract("zeal abate morose")
		if !slices.Equal(got, want) {
			t.Fatalf("得到 %v, 想要 %v", got, want)
		}
	}
}

// Scenario: 请求不是 JSON，返回 400；没有生词，返回空列表而不是 null
func TestHandleExtract_Edges(t *testing.T) {
	dict = map[string]Entry{}

	// When: 发一段不是 JSON 的内容
	// Then: 400
	rec := httptest.NewRecorder()
	handleExtract(rec, httptest.NewRequest("POST", "/v1/extract", strings.NewReader("not json")))
	if rec.Code != 400 {
		t.Errorf("不是 JSON: 状态码 %d, 想要 400", rec.Code)
	}

	// When: 发一段没有生词的文字
	// Then: {"words":[]}
	rec = httptest.NewRecorder()
	handleExtract(rec, httptest.NewRequest("POST", "/v1/extract", strings.NewReader(`{"text":""}`)))
	if got := strings.TrimSpace(rec.Body.String()); got != `{"words":[]}` {
		t.Errorf("没有生词: 返回 %s, 想要 {\"words\":[]}", got)
	}
}
