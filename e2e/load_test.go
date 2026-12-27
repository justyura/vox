//go:build e2e && loadtest

package e2e

import (
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"
)

// TestTranscriptionLoad 测一批账号同时提交转写任务。运行时使用 -parallel=10。
func TestTranscriptionLoad(t *testing.T) {
	audio, err := os.ReadFile("testdata/jfk.mp3")
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 5 * time.Second}

	cases := []struct {
		users  int
		rounds int
	}{
		{users: 1, rounds: 2},
		{users: 3, rounds: 2},
		{users: 5, rounds: 2},
		{users: 10, rounds: 10},
	}
	for _, testCase := range cases {
		t.Run(fmt.Sprintf("%02d-users", testCase.users), func(t *testing.T) {
			for round := 1; round <= testCase.rounds; round++ {
				t.Run(fmt.Sprintf("round-%02d", round), func(t *testing.T) {
					runLoadRound(t, client, audio, testCase.users, round)
				})
			}
		})
	}
}

func runLoadRound(t *testing.T, client *http.Client, audio []byte, users, round int) {
	type preparedUser struct {
		token  string
		fileID string
	}

	// 先为本轮所有账号登录并上传音频。
	prepared := make([]preparedUser, users)
	for i := range prepared {
		_, token := signupAndLogin(t, client)
		fileID := uploadAndConfirm(t, client, token, "jfk.mp3", audio)
		prepared[i] = preparedUser{token: token, fileID: fileID}
	}

	for i, user := range prepared {
		t.Run(fmt.Sprintf("user-%02d", i+1), func(t *testing.T) {
			// 本轮的子测试全部到达这里后，一起提交任务。
			t.Parallel()
			started := time.Now()
			taskID := createTranscriptionTask(t, client, user.token, user.fileID)
			t.Logf("BENCH_SAMPLE users=%d round=%d task=%s", users, round, taskID)

			task := getTask(t, client, user.token, taskID)
			task = waitForTranscription(t, client, user.token, task, started, 90*time.Second)
			checkTranscript(t, client, user.token, task.OutputFileID)
		})
	}
}
