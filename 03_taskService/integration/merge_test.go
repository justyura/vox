//go:build integration

package integration_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/justyura/vox/03_taskService/internal/meta"
	"github.com/justyura/vox/03_taskService/internal/model"
	taskpb "github.com/justyura/vox/03_taskService/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// 缺片时不签地址、不发消息。收齐后只派发一次，用父任务 ID 和各片真实时间范围。
func TestDispatchMerge(t *testing.T) {
	job := newTranscribingJob(t, testDB(t))
	job.completeParts(t, 3, 5, 1, 4)
	before := job.files.links

	err := job.tasks.DispatchMerge(job.ctx, job.parent.TaskID)
	if !errors.Is(err, meta.ErrMergeDispatchNotReady) {
		t.Fatalf("缺第 2 片时应拒绝合并，得到 %v", err)
	}
	job.checkParent(t, "transcribe-long", model.StatusPending)
	job.checkMergeCount(t, 0)
	if job.files.links != before {
		t.Fatal("结果未收齐时不应申请合并地址")
	}

	job.completeParts(t, 2)
	job.checkParent(t, "merge", model.StatusPending)
	job.dispatchMerge(t)
	job.checkMergeCount(t, 1)
	job.checkMergeMessage(t)
	after := job.files.links
	if after.downloads-before.downloads != 5 || after.uploads-before.uploads != 1 {
		t.Fatal("合并应申请 5 个 JSON 下载地址和 1 个最终上传地址")
	}

	// 新的 03 实例只靠 PostgreSQL 判断是否已经派发。
	restarted := job.newServer(job.queue)
	if err := restarted.DispatchMerge(job.ctx, job.parent.TaskID); err != nil {
		t.Fatalf("重复派发应安全返回: %v", err)
	}
	job.checkMergeCount(t, 1)
	job.checkParent(t, "merge", model.StatusDispatched)
	if job.files.links != after {
		t.Error("重复派发不应重新签发地址")
	}
}

// 签名或发送失败后仍可重试。两个 03 实例并发重试，合计只能发出 1 条合并消息。
func TestDispatchMerge_Retry(t *testing.T) {
	job := newPendingMerge(t, testDB(t))
	id := job.parent.TaskID
	third := job.storedParts(t)[2].ResultFileID.String()

	job.files.confirmed[third] = false
	if err := job.tasks.DispatchMerge(job.ctx, id); err == nil {
		t.Fatal("拿不到第 3 片的下载地址时不能发送残缺的清单")
	}
	job.checkMergeCount(t, 0)
	job.checkParent(t, "merge", model.StatusPending)

	job.files.confirmed[third] = true
	job.queue.publishErr = errors.New("模拟 RabbitMQ 发送失败")
	if err := job.tasks.DispatchMerge(job.ctx, id); !errors.Is(err, job.queue.publishErr) {
		t.Fatalf("应返回队列发送错误，得到 %v", err)
	}
	job.checkMergeCount(t, 0)
	job.checkParent(t, "merge", model.StatusPending)

	// 独立记录各实例的发送结果，不能靠共享的队列去重。
	first, second := &fakeQueue{}, &fakeQueue{}
	a, b := job.newServer(first), job.newServer(second)
	runTogether(t,
		func() error { return a.DispatchMerge(job.ctx, id) },
		func() error { return b.DispatchMerge(job.ctx, id) },
	)
	if got := len(first.merges) + len(second.merges); got != 1 {
		t.Fatalf("并发重试只应发出 1 条合并消息，实际 %d 条", got)
	}
	job.checkParent(t, "merge", model.StatusDispatched)
}

// 合并上报决定用户看到的最终状态。成功须确认非空 JSON；失败、迟到和并发上报不能改写终态。
func TestReportMerge(t *testing.T) {
	db := testDB(t)
	t.Run("确认最终文件后完成父任务，重复上报不再确认", func(t *testing.T) {
		job := newPendingMerge(t, db)
		job.dispatchMerge(t)
		calls := job.files.callsToComplete

		job.reportMerge(t, model.StatusProcessing, codes.OK)
		job.checkMerge(t, model.StatusProcessing)
		if job.files.callsToComplete != calls {
			t.Fatal("刚开始合并时不应确认文件")
		}
		job.reportMerge(t, model.StatusCompleted, codes.OK)
		finished := job.checkMerge(t, model.StatusCompleted).FinishedAt.AsTime()
		if job.files.callsToComplete != calls+1 || !job.files.confirmed[job.parent.OutputFileID.String()] {
			t.Fatal("只能确认一次父任务的最终 JSON")
		}

		for _, state := range []string{model.StatusCompleted, model.StatusProcessing, model.StatusFailed} {
			job.reportMerge(t, state, codes.OK)
		}
		again := job.checkMerge(t, model.StatusCompleted)
		if job.files.callsToComplete != calls+1 || !again.FinishedAt.AsTime().Equal(finished) {
			t.Error("重复或迟到的上报不能再次确认文件或改写结束时间")
		}
	})

	t.Run("最终文件缺失或为空时不能完成，补传后可以重报", func(t *testing.T) {
		job := newPendingMerge(t, db)
		job.dispatchMerge(t)
		job.reportMerge(t, model.StatusProcessing, codes.OK)

		job.files.missing = job.parent.OutputFileID.String()
		job.reportMerge(t, model.StatusCompleted, codes.FailedPrecondition)
		job.checkMerge(t, model.StatusProcessing)
		if !job.files.checkedMissing {
			t.Fatal("应向 02 核实最终文件")
		}
		job.files.missing = ""
		job.files.empty = job.parent.OutputFileID.String()
		job.reportMerge(t, model.StatusCompleted, codes.FailedPrecondition)
		job.checkMerge(t, model.StatusProcessing)

		job.files.empty = ""
		job.reportMerge(t, model.StatusCompleted, codes.OK)
		job.checkMerge(t, model.StatusCompleted)
	})

	t.Run("合并失败时直接结束父任务，不确认文件", func(t *testing.T) {
		job := newPendingMerge(t, db)
		job.dispatchMerge(t)
		calls := job.files.callsToComplete

		job.reportMerge(t, model.StatusProcessing, codes.OK)
		job.reportMerge(t, model.StatusFailed, codes.OK)
		job.checkMerge(t, model.StatusFailed)
		job.reportMerge(t, model.StatusCompleted, codes.OK) // 迟到的成功上报
		job.checkMerge(t, model.StatusFailed)
		if job.files.callsToComplete != calls {
			t.Error("失败后不应确认最终文件")
		}
	})

	t.Run("合并消息尚未派发时不能改变父任务状态", func(t *testing.T) {
		job := newPendingMerge(t, db)
		calls := job.files.callsToComplete
		for _, state := range []string{model.StatusCompleted, model.StatusProcessing, model.StatusFailed} {
			job.reportMerge(t, state, codes.FailedPrecondition)
			job.checkMerge(t, model.StatusPending)
		}
		if job.files.callsToComplete != calls {
			t.Error("未派发的任务不应确认最终文件")
		}
	})

	t.Run("两个完成上报同时到达也只确认一次最终文件", func(t *testing.T) {
		job := newPendingMerge(t, db)
		job.dispatchMerge(t)
		job.reportMerge(t, model.StatusProcessing, codes.OK)
		calls := job.files.callsToComplete

		complete := func() error { return job.updateStatus(job.parent.TaskID.String(), "merge", model.StatusCompleted) }
		runTogether(t, complete, complete)
		job.checkMerge(t, model.StatusCompleted)
		if got := job.files.callsToComplete - calls; got != 1 {
			t.Errorf("最终文件应只确认一次，实际 %d 次", got)
		}
	})
}

func newPendingMerge(t *testing.T, db *meta.Postgres) *job {
	t.Helper()
	job := newTranscribingJob(t, db)
	job.completeParts(t, 1, 2, 3, 4, 5)
	job.checkParent(t, "merge", model.StatusPending)
	return job
}

// 目前收齐结果只进入 merge/pending，仍需显式调用派发。
func (j *job) dispatchMerge(t *testing.T) {
	t.Helper()
	if err := j.tasks.DispatchMerge(j.ctx, j.parent.TaskID); err != nil {
		t.Fatal(err)
	}
	j.checkMerge(t, model.StatusDispatched)
}

func (j *job) reportMerge(t *testing.T, state string, want codes.Code) {
	t.Helper()
	err := j.updateStatus(j.parent.TaskID.String(), "merge", state)
	if status.Code(err) != want {
		t.Fatalf("上报 merge/%s 应返回 %s，得到 %v", state, want, err)
	}
}

// 和 01 一样通过 GetTask 核实用户可见的状态、结果文件和结束时间。
func (j *job) checkMerge(t *testing.T, want string) *taskpb.Task {
	t.Helper()
	resp, err := j.rpc.GetTask(j.ctx, &taskpb.GetTaskRequest{TaskId: j.parent.TaskID.String()})
	if err != nil {
		t.Fatal(err)
	}
	got := resp.GetTask()
	if got.GetStage() != "merge" || got.GetStatus() != want {
		t.Fatalf("期望 merge/%s，实际为 %s/%s", want, got.GetStage(), got.GetStatus())
	}
	if got.OutputFileId != j.parent.OutputFileID.String() {
		t.Fatal("父任务的输出文件 ID 应始终指向整份转写稿")
	}
	ended := want == model.StatusCompleted || want == model.StatusFailed
	if (got.FinishedAt != nil) != ended {
		t.Fatalf("merge/%s 的结束时间不正确: %v", want, got.FinishedAt)
	}
	return got
}

func (j *job) checkMergeCount(t *testing.T, want int) {
	t.Helper()
	if len(j.queue.merges) != want || len(j.queue.sent) != len(j.parts) {
		t.Fatalf("期望 %d 条合并消息且不重发切片，实际合并 %d 条、切片 %d 条", want, len(j.queue.merges), len(j.queue.sent))
	}
}

// 用独立结构解码 04 将收到的消息，防止生产者和测试共用错误的 JSON 标签。
func (j *job) checkMergeMessage(t *testing.T) {
	t.Helper()
	msg := j.queue.merges[0]
	if msg.route != "merge" {
		t.Fatalf("合并消息应发往 merge，实际为 %q", msg.route)
	}
	var body struct {
		JobID     uuid.UUID `json:"job_id"`
		OutputURL string    `json:"output_url"`
		Segments  []struct {
			Index     int    `json:"index"`
			StartMS   int64  `json:"start_ms"`
			EndMS     int64  `json:"end_ms"`
			ResultURL string `json:"result_url"`
		} `json:"segments"`
	}
	if err := json.Unmarshal(msg.body, &body); err != nil {
		t.Fatal(err)
	}
	if body.JobID != j.parent.TaskID || body.OutputURL != "https://upload.invalid/"+j.parent.OutputFileID.String() {
		t.Fatal("合并消息必须使用父任务 ID 和预留的最终上传地址")
	}
	plan, parts := fiveSegments(), j.storedParts(t)
	if len(body.Segments) != len(plan) {
		t.Fatalf("合并消息应有 5 片，实际 %d 片", len(body.Segments))
	}
	for i, got := range body.Segments {
		want := plan[i]
		if got.Index != int(want.Index) || got.StartMS != want.StartMs || got.EndMS != want.EndMs {
			t.Errorf("第 %d 片编号或时间范围不符，期望 %+v，实际 %+v", i+1, want, got)
		}
		if got.ResultURL != "https://download.invalid/"+parts[i].ResultFileID.String() {
			t.Errorf("第 %d 片必须指向该片的 JSON，不是 WAV 或其他切片的结果", i+1)
		}
		if j.parent.OutputFileID == parts[i].ResultFileID {
			t.Errorf("最终文件不能覆盖第 %d 片的转写结果", i+1)
		}
	}
}
