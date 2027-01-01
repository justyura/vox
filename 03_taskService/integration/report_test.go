//go:build integration

package integration_test

import (
	"testing"

	"github.com/justyura/vox/03_taskService/internal/meta"
	"github.com/justyura/vox/03_taskService/internal/model"
	taskpb "github.com/justyura/vox/03_taskService/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// 第 3 片先完成：只确认它的 JSON，只更新这一行，父任务继续等其余 4 片。
func TestReportSegment_ThirdFinishesFirst(t *testing.T) {
	job := newTranscribingJob(t, testDB(t))
	before := job.storedParts(t)
	if before[2].ID != job.queue.sent[2].id || before[2].Status != model.StatusDispatched {
		t.Fatal("上报前应能在数据库中找到已派发的第 3 片")
	}
	calls := job.files.callsToComplete

	job.completeParts(t, 3)

	if job.files.callsToComplete != calls+1 || !job.files.confirmed[before[2].ResultFileID.String()] {
		t.Error("03 应只向 02 确认第 3 片的转写结果文件")
	}
	before[2].Status = model.StatusCompleted
	for i, got := range job.storedParts(t) {
		if got != before[i] {
			t.Errorf("第 %d 片上报后为 %+v，期望 %+v", i+1, got, before[i])
		}
	}
	job.checkParent(t, "transcribe-long", model.StatusPending)
}

// 结果缺失或为空时保持 processing；补传可完成，过期阶段和迟到上报不覆盖进度。
func TestReportSegment_Retry(t *testing.T) {
	job := newTranscribingJob(t, testDB(t))
	first := job.queue.sent[0]
	resultID := job.storedParts(t)[0].ResultFileID.String()
	calls := job.files.callsToComplete

	if err := job.updateStatus(first.id.String(), "transcode", model.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	job.checkPart(t, 1, model.StatusDispatched)
	job.reportPart(t, 1, model.StatusProcessing, codes.OK)
	job.checkPart(t, 1, model.StatusProcessing)
	if job.files.callsToComplete != calls {
		t.Fatal("过期阶段或 processing 上报不应确认结果文件")
	}

	job.files.missing = resultID
	job.reportPart(t, 1, model.StatusCompleted, codes.FailedPrecondition)
	job.checkPart(t, 1, model.StatusProcessing)
	if !job.files.checkedMissing {
		t.Fatal("应向 02 检查第 1 片的结果文件")
	}
	job.files.missing = ""
	job.files.empty = resultID
	job.reportPart(t, 1, model.StatusCompleted, codes.FailedPrecondition)
	job.checkPart(t, 1, model.StatusProcessing)

	job.files.empty = "" // 04 补传成功
	job.completeParts(t, 1)
	job.checkPart(t, 1, model.StatusCompleted)
	calls = job.files.callsToComplete
	for _, state := range []string{model.StatusCompleted, model.StatusProcessing, model.StatusFailed} {
		job.reportPart(t, 1, state, codes.OK)
		job.checkPart(t, 1, model.StatusCompleted)
	}
	if job.files.callsToComplete != calls {
		t.Error("已完成的切片不应重复确认结果文件")
	}
}

// 第 1 片失败时不确认结果。其余 4 片全部成功也不能触发合并。
func TestReportSegment_Failed(t *testing.T) {
	job := newTranscribingJob(t, testDB(t))
	calls := job.files.callsToComplete

	job.reportPart(t, 1, model.StatusFailed, codes.OK)
	job.checkPart(t, 1, model.StatusFailed)
	job.checkParent(t, "transcribe-long", model.StatusPending)
	if job.files.callsToComplete != calls {
		t.Error("失败的切片不应向 02 确认结果文件")
	}

	job.completeParts(t, 2, 3, 4, 5)
	job.checkParent(t, "transcribe-long", model.StatusPending)
}

// 收到 5 次通知不等于收齐 5 片。只在最后一个不同的切片完成后进入等待合并阶段。
func TestReportSegment_ReadyToMerge(t *testing.T) {
	job := newTranscribingJob(t, testDB(t))
	for _, number := range []int{5, 1, 3, 4, 3} { // 第 3 片重复，仍缺第 2 片
		job.completeParts(t, number)
		job.checkParent(t, "transcribe-long", model.StatusPending)
	}

	job.completeParts(t, 2)
	job.checkParent(t, "merge", model.StatusPending)
	for i, part := range job.storedParts(t) {
		if part.Status != model.StatusCompleted {
			t.Fatalf("第 %d 片仍为 %s，期望 completed", i+1, part.Status)
		}
	}

	// 迟到的 04 上报、06 上传通知、派发循环最后一次检查都不能重做已完成的工作。
	calls := job.files.callsToComplete
	job.completeParts(t, 2)
	job.notifyComplete(t, codes.OK)
	if job.files.callsToComplete != calls {
		t.Error("等待合并时不应再次确认文件")
	}
	sent, err := job.db.DispatchNextSegment(job.ctx, job.parent.TaskID, func(model.SegmentJob) error {
		t.Error("等待合并时不应再派发切片")
		return nil
	})
	if err != nil || sent {
		t.Errorf("派发循环应正常结束，得到 sent=%v, err=%v", sent, err)
	}
	job.checkParent(t, "merge", model.StatusPending)
}

// 两个 Worker 同时完成最后两片，父任务不能因并发更新卡在转写阶段。
func TestReportSegment_ReadyToMergeConcurrent(t *testing.T) {
	job := newTranscribingJob(t, testDB(t))
	job.completeParts(t, 1, 2, 3)
	job.checkParent(t, "transcribe-long", model.StatusPending)

	runTogether(t,
		func() error { return job.updatePart(4, model.StatusCompleted) },
		func() error { return job.updatePart(5, model.StatusCompleted) },
	)
	job.checkParent(t, "merge", model.StatusPending)
}

// 只走真实上传完成入口，不能手动派发来掩盖自动派发的回归。
func newTranscribingJob(t *testing.T, db *meta.Postgres) *job {
	t.Helper()
	job := newFiveSegmentJob(t, db)
	job.notifyComplete(t, codes.OK)
	job.checkAllDispatched(t)
	return job
}

func (j *job) updateStatus(id, stage, state string) error {
	_, err := j.rpc.UpdateStatus(j.ctx, &taskpb.UpdateStatusRequest{TaskId: id, Stage: stage, Status: state})
	return err
}

// 模拟 04：上报时使用消息中的切片 ID 和队列名，不使用父任务 ID。
func (j *job) updatePart(number int, state string) error {
	msg := j.queue.sent[number-1]
	return j.updateStatus(msg.id.String(), msg.route, state)
}

func (j *job) reportPart(t *testing.T, number int, state string, want codes.Code) {
	t.Helper()
	if err := j.updatePart(number, state); status.Code(err) != want {
		t.Fatalf("第 %d 片上报 %s 应返回 %s，得到 %v", number, state, want, err)
	}
}

func (j *job) completeParts(t *testing.T, numbers ...int) {
	t.Helper()
	for _, number := range numbers {
		j.reportPart(t, number, model.StatusCompleted, codes.OK)
	}
}

func (j *job) checkPart(t *testing.T, number int, want string) {
	t.Helper()
	if got := j.storedParts(t)[number-1].Status; got != want {
		t.Fatalf("第 %d 片状态为 %s，期望 %s", number, got, want)
	}
}
