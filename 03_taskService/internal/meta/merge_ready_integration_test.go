//go:build integration

package meta_test

import (
	"context"
	"testing"
	"time"

	"github.com/justyura/vox/03_taskService/internal/meta"
	"github.com/justyura/vox/03_taskService/internal/model"
	taskpb "github.com/justyura/vox/03_taskService/proto"
)

// 5 片可能乱序完成。只有收齐 5 份不同的结果，父任务才能进入等待合并阶段。
func TestReportSegment_ReadyToMerge(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	store := meta.NewTestPostgres(t, ctx)
	parent := newTranscodingTask(t, ctx, store)
	files := newSegmentFiles(parent)
	messages := dispatchFiveSegments(t, ctx, store, parent, files)
	reports := newTaskClient(t, store, files)

	// 用第 1～5 片描述完成顺序，发给 03 的仍是消息里的切片 ID。
	complete := func(number int) {
		t.Helper()
		if err := reportCompleted(ctx, reports, messages[number-1]); err != nil {
			t.Fatalf("第 %d 片上报完成失败: %v", number, err)
		}
	}

	// 第 5 片先到，第 3 片重复上报。共收到 5 次上报，但还缺第 2 片。
	for _, number := range []int{5, 1, 3, 4, 3} {
		complete(number)
		checkTaskStage(t, ctx, store, parent, "transcribe-long", model.StatusPending)
	}

	complete(2)
	parts := meta.ReadTestSegments(t, ctx, store, parent.TaskID)
	if len(parts) != 5 {
		t.Fatalf("数据库中应有 5 片，实际为 %d 片", len(parts))
	}
	for i, part := range parts {
		if part.Status != model.StatusCompleted {
			t.Fatalf("第 %d 片仍为 %s，期望 completed", i+1, part.Status)
		}
	}

	// 合并后的整份转写稿还没生成，用户的任务不能提前结束。
	current, err := store.Get(ctx, parent.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if current.Stage != "merge" || current.Status != model.StatusPending {
		t.Errorf("5 片均已完成，父任务应为 merge/pending，实际为 %s/%s", current.Stage, current.Status)
	}
	if current.FinishedAt != nil || current.OutputFileID != parent.OutputFileID {
		t.Error("等待合并时不应写入完成时间或替换父任务的输出文件")
	}

	// 迟到的完成上报、06 的上传确认和派发循环最后一次检查都应安全返回。
	calls := files.callsToComplete
	complete(2)
	if _, err := reports.CompleteSegments(ctx, &taskpb.CompleteSegmentsRequest{TaskId: parent.TaskID.String()}); err != nil {
		t.Errorf("重试上传确认失败: %v", err)
	}
	if files.callsToComplete != calls {
		t.Error("等待合并时不应再次确认文件")
	}
	sent, err := store.DispatchNextSegment(ctx, parent.TaskID, func(model.SegmentJob) error {
		t.Error("等待合并时不应再派发切片")
		return nil
	})
	if err != nil || sent {
		t.Errorf("派发循环应正常结束，得到 sent=%v, err=%v", sent, err)
	}
	checkTaskStage(t, ctx, store, parent, "merge", model.StatusPending)
}

// 最后两个 Worker 同时上报，不能因为彼此都认为还差一片而卡在转写阶段。
func TestReportSegment_ReadyToMergeConcurrent(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	store := meta.NewTestPostgres(t, ctx)
	parent := newTranscodingTask(t, ctx, store)
	files := newSegmentFiles(parent)
	messages := dispatchFiveSegments(t, ctx, store, parent, files)
	reports := newTaskClient(t, store, files)

	for _, msg := range messages[:3] {
		if err := reportCompleted(ctx, reports, msg); err != nil {
			t.Fatal(err)
		}
	}
	checkTaskStage(t, ctx, store, parent, "transcribe-long", model.StatusPending)

	start := make(chan struct{})
	errs := make(chan error, 2)
	for _, msg := range messages[3:] {
		go func() {
			<-start
			errs <- reportCompleted(ctx, reports, msg)
		}()
	}
	close(start)
	for range 2 {
		if err := <-errs; err != nil {
			t.Errorf("并发上报失败: %v", err)
		}
	}
	checkTaskStage(t, ctx, store, parent, "merge", model.StatusPending)
}
