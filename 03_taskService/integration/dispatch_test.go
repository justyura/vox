//go:build integration

package integration_test

import (
	"errors"
	"testing"

	"github.com/justyura/vox/03_taskService/internal/meta"
	"github.com/justyura/vox/03_taskService/internal/model"
	taskpb "github.com/justyura/vox/03_taskService/proto"
	"google.golang.org/grpc/codes"
)

// 06 只通知上传完成。检查 03 是否等齐所有 WAV 后自动派发，并且不会因重复通知重发。
func TestCompleteSegments_AutoDispatch(t *testing.T) {
	db := testDB(t)
	t.Run("5 片传齐，通知一次就派发 5 条转写消息", func(t *testing.T) {
		job := newFiveSegmentJob(t, db)
		job.notifyComplete(t, codes.OK)
		job.checkAllDispatched(t)
	})

	t.Run("缺第 5 片时一条也不发，补齐后再派发", func(t *testing.T) {
		job := newFiveSegmentJob(t, db)
		job.files.missing = job.parts[4].FileId
		job.notifyComplete(t, codes.FailedPrecondition)
		job.checkNotDispatched(t)

		job.files.missing = "" // 06 补传第 5 片
		job.notifyComplete(t, codes.OK)
		job.checkAllDispatched(t)
	})

	t.Run("同一通知发两次，仍然只派发 5 次", func(t *testing.T) {
		job := newFiveSegmentJob(t, db)
		job.notifyComplete(t, codes.OK)
		job.checkAllDispatched(t)

		job.notifyComplete(t, codes.OK)
		if got := len(job.queue.attempts); got != 5 {
			t.Errorf("重复通知后应累计只派发 5 次，实际 %d 次", got)
		}
	})
}

// 第 4 条明确发送失败，换一个 03 实例接收重试通知，只能续发第 4、5 片。
func TestDispatchSegments_Retry(t *testing.T) {
	job := newFiveSegmentJob(t, testDB(t))
	id := job.parent.TaskID
	job.queue.failAt = 4

	// 未确认上传前，即使直接要求派发也必须拒绝。
	err := job.tasks.DispatchSegments(job.ctx, id)
	if !errors.Is(err, meta.ErrSegmentDispatchNotReady) || len(job.queue.attempts) != 0 {
		t.Fatalf("切片上传未确认时应拒绝派发，得到 %v", err)
	}

	if err := job.tasks.CompleteSegments(job.ctx, id); err == nil {
		t.Fatal("第 4 条发送失败，上传完成通知应返回派发错误")
	}
	job.checkParent(t, "transcribe-long", model.StatusPending)
	job.checkAttempts(t, 1, 2, 3, 4)
	if got := len(job.queue.sent); got != 3 {
		t.Fatalf("第 4 条失败时应已成功发送 3 条，实际 %d 条", got)
	}

	restarted := job.newServer(job.queue)
	if err := restarted.CompleteSegments(job.ctx, id); err != nil {
		t.Fatalf("重发上传完成通知后恢复派发失败: %v", err)
	}
	job.checkAttempts(t, 1, 2, 3, 4, 4, 5)
	job.checkAllDispatched(t)
	if job.queue.failedOutput != job.queue.sent[3].output {
		t.Error("重试第 4 片应复用原来的结果文件")
	}

	if err := restarted.DispatchSegments(job.ctx, id); err != nil {
		t.Fatal(err)
	}
	job.checkAttempts(t, 1, 2, 3, 4, 4, 5)
}

// 10 分钟录音：第一个切点在静音处，第 2、3 片保留 4 秒重叠。
func fiveSegments() []*taskpb.SegmentRange {
	return []*taskpb.SegmentRange{
		{Index: 0, StartMs: 0, EndMs: 117_600},
		{Index: 1, StartMs: 117_600, EndMs: 242_000},
		{Index: 2, StartMs: 238_000, EndMs: 360_000},
		{Index: 3, StartMs: 360_000, EndMs: 480_000},
		{Index: 4, StartMs: 480_000, EndMs: 600_000},
	}
}

func newFiveSegmentJob(t *testing.T, db *meta.Postgres) *job {
	t.Helper()
	job := newJob(t, db)
	job.prepare(t, fiveSegments())
	return job
}

// 场景里用第 1～5 片描述顺序，队列实际发送的是子任务 UUID。
func (j *job) checkAttempts(t *testing.T, numbers ...int) {
	t.Helper()
	if got := len(j.queue.attempts); got != len(numbers) {
		t.Fatalf("应按 %v 尝试发送，实际尝试 %d 次", numbers, got)
	}
	for i, n := range numbers {
		if j.queue.attempts[i].String() != j.parts[n-1].SegmentId {
			t.Fatalf("第 %d 次应尝试发送第 %d 片", i+1, n)
		}
	}
}

func (j *job) checkNotDispatched(t *testing.T) {
	t.Helper()
	if !j.files.checkedMissing {
		t.Fatal("03 没有向 02 核实缺失的切片")
	}
	if len(j.queue.attempts) != 0 || len(j.queue.merges) != 0 {
		t.Fatal("切片未传齐，不应尝试派发")
	}
	j.checkParent(t, "transcode", model.StatusProcessing)
}

func (j *job) checkAllDispatched(t *testing.T) {
	t.Helper()
	j.checkParent(t, "transcribe-long", model.StatusPending)
	if got := len(j.queue.sent); got != len(j.parts) || len(j.queue.merges) != 0 {
		t.Fatalf("应只派发 %d 条转写消息，实际转写 %d 条、合并 %d 条", len(j.parts), got, len(j.queue.merges))
	}
	if len(j.files.confirmed) != len(j.parts) {
		t.Fatal("应向 02 确认全部 WAV，不能提前确认结果文件")
	}
	outputs := make(map[string]bool)
	for i, msg := range j.queue.sent {
		part := j.parts[i]
		if !j.files.confirmed[part.FileId] || msg.id.String() != part.SegmentId || msg.input != "https://download.invalid/"+part.FileId {
			t.Errorf("第 %d 片未确认，或消息中的任务 ID、输入文件不匹配", i+1)
		}
		if msg.route != "transcribe-long" || msg.language != j.parent.Language {
			t.Errorf("第 %d 片的队列或语言错误", i+1)
		}
		if msg.output == "" || outputs[msg.output] {
			t.Errorf("第 %d 片缺少独立的结果上传地址", i+1)
		}
		outputs[msg.output] = true
	}
}
