//go:build integration

package meta_test

import (
	"context"
	"testing"
	"time"

	client "github.com/justyura/vox/03_taskService/internal/fileclient"
	"github.com/justyura/vox/03_taskService/internal/meta"
	"github.com/justyura/vox/03_taskService/internal/model"
	"github.com/justyura/vox/03_taskService/internal/service"
	taskpb "github.com/justyura/vox/03_taskService/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// 切片转写完成不代表用户拿到了整份稿子。03 必须确认最终 JSON，才能结束父任务。
func TestReportMerge(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	store := meta.NewTestPostgres(t, ctx)

	t.Run("确认最终文件后完成父任务，重复上报不再确认", func(t *testing.T) {
		job := newPendingMerge(t, ctx, store)
		job.dispatch(t, ctx, store)
		calls := job.files.callsToComplete
		if err := job.report(ctx, model.StatusProcessing); err != nil {
			t.Fatalf("03 接收 merge/processing 失败: %v", err)
		}
		job.checkTask(t, ctx, model.StatusProcessing)
		if job.files.callsToComplete != calls {
			t.Fatal("刚开始合并时不应向 02 确认文件")
		}

		if err := job.report(ctx, model.StatusCompleted); err != nil {
			t.Fatalf("03 接收 merge/completed 失败: %v", err)
		}
		finished := job.checkTask(t, ctx, model.StatusCompleted)
		if job.files.callsToComplete != calls+1 || !job.files.confirmed[job.outputID] {
			t.Fatal("03 应只向 02 确认一次父任务的最终 JSON")
		}

		for _, state := range []string{model.StatusCompleted, model.StatusProcessing, model.StatusFailed} {
			if err := job.report(ctx, state); err != nil {
				t.Fatal(err)
			}
		}
		again := job.checkTask(t, ctx, model.StatusCompleted)
		if job.files.callsToComplete != calls+1 || !again.FinishedAt.AsTime().Equal(finished.FinishedAt.AsTime()) {
			t.Error("重复或迟到的上报不能重新确认文件或改写结束时间")
		}
	})

	t.Run("最终文件缺失或为空时不能完成，补传后可以重报", func(t *testing.T) {
		job := newPendingMerge(t, ctx, store)
		job.dispatch(t, ctx, store)
		if err := job.report(ctx, model.StatusProcessing); err != nil {
			t.Fatal(err)
		}

		job.files.missing = job.outputID
		if err := job.report(ctx, model.StatusCompleted); status.Code(err) != codes.FailedPrecondition || !job.files.checkedMissing {
			t.Fatalf("最终文件缺失时应拒绝完成，得到 %v", err)
		}
		job.checkTask(t, ctx, model.StatusProcessing)
		job.files.missing = ""

		job.files.empty = job.outputID
		if err := job.report(ctx, model.StatusCompleted); status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("最终文件为 0 字节时应拒绝完成，得到 %v", err)
		}
		job.checkTask(t, ctx, model.StatusProcessing)
		job.files.empty = ""

		if err := job.report(ctx, model.StatusCompleted); err != nil {
			t.Fatalf("补传最终文件后上报失败: %v", err)
		}
		job.checkTask(t, ctx, model.StatusCompleted)
	})

	t.Run("合并失败时直接结束父任务，不确认文件", func(t *testing.T) {
		job := newPendingMerge(t, ctx, store)
		job.dispatch(t, ctx, store)
		calls := job.files.callsToComplete
		for _, state := range []string{model.StatusProcessing, model.StatusFailed} {
			if err := job.report(ctx, state); err != nil {
				t.Fatalf("上报 merge/%s 失败: %v", state, err)
			}
		}
		job.checkTask(t, ctx, model.StatusFailed)
		if err := job.report(ctx, model.StatusCompleted); err != nil {
			t.Fatal(err)
		}
		job.checkTask(t, ctx, model.StatusFailed)
		if job.files.callsToComplete != calls {
			t.Error("合并失败或失败后收到迟到的 completed 都不应确认文件")
		}
	})

	t.Run("合并消息尚未派发时不能改变父任务状态", func(t *testing.T) {
		job := newPendingMerge(t, ctx, store)
		calls := job.files.callsToComplete
		for _, state := range []string{model.StatusCompleted, model.StatusProcessing, model.StatusFailed} {
			if err := job.report(ctx, state); status.Code(err) != codes.FailedPrecondition {
				t.Fatalf("尚未派发时上报 %s 应返回 FailedPrecondition，得到 %v", state, err)
			}
			job.checkTask(t, ctx, model.StatusPending)
		}
		if job.files.callsToComplete != calls {
			t.Error("未派发的任务不应确认最终文件")
		}
	})

	t.Run("两个完成上报同时到达也只确认一次最终文件", func(t *testing.T) {
		job := newPendingMerge(t, ctx, store)
		job.dispatch(t, ctx, store)
		if err := job.report(ctx, model.StatusProcessing); err != nil {
			t.Fatal(err)
		}
		calls := job.files.callsToComplete
		start := make(chan struct{})
		errs := make(chan error, 2)
		for range 2 {
			go func() {
				<-start
				errs <- job.report(ctx, model.StatusCompleted)
			}()
		}
		close(start)
		for range 2 {
			if err := <-errs; err != nil {
				t.Errorf("并发上报失败: %v", err)
			}
		}
		job.checkTask(t, ctx, model.StatusCompleted)
		if got := job.files.callsToComplete - calls; got != 1 {
			t.Errorf("最终文件应只确认一次，实际 %d 次", got)
		}
	})
}

type mergeReportJob struct {
	parent   *model.Task
	outputID string
	files    *segmentFiles
	reports  taskpb.TaskManagerClient
}

// 复用切片派发和上报流程，让真实 PostgreSQL 中的父任务自然进入 merge/pending。
func newPendingMerge(t *testing.T, ctx context.Context, store *meta.Postgres) mergeReportJob {
	t.Helper()
	parent := newTranscodingTask(t, ctx, store)
	files := newSegmentFiles(parent)
	files.names[parent.OutputFileID.String()] = "result-" + parent.TaskID.String()
	messages := dispatchFiveSegments(t, ctx, store, parent, files)
	reports := newTaskClient(t, store, files)
	for _, msg := range messages {
		if err := reportCompleted(ctx, reports, msg); err != nil {
			t.Fatal(err)
		}
	}
	checkTaskStage(t, ctx, store, parent, "merge", model.StatusPending)
	return mergeReportJob{parent: parent, outputID: parent.OutputFileID.String(), files: files, reports: reports}
}

func (job mergeReportJob) dispatch(t *testing.T, ctx context.Context, store *meta.Postgres) {
	t.Helper()
	tasks := service.NewTaskServer(store, client.NewGRPCClient(job.files), &mergeQueue{}, 300)
	if err := tasks.DispatchMerge(ctx, job.parent.TaskID); err != nil {
		t.Fatal(err)
	}
	job.checkTask(t, ctx, model.StatusDispatched)
}

// 和 04 一样通过 gRPC 上报，合并使用父任务 ID，不是任意一片的 ID。
func (job mergeReportJob) report(ctx context.Context, state string) error {
	_, err := job.reports.UpdateStatus(ctx, &taskpb.UpdateStatusRequest{
		TaskId: job.parent.TaskID.String(), Stage: "merge", Status: state,
	})
	return err
}

// 从 01 查询任务时使用的接口核对用户能看到的状态、结果文件和结束时间。
func (job mergeReportJob) checkTask(t *testing.T, ctx context.Context, want string) *taskpb.Task {
	t.Helper()
	resp, err := job.reports.GetTask(ctx, &taskpb.GetTaskRequest{TaskId: job.parent.TaskID.String()})
	if err != nil {
		t.Fatal(err)
	}
	got := resp.GetTask()
	if got.GetStage() != "merge" || got.GetStatus() != want {
		t.Fatalf("期望 merge/%s，实际为 %s/%s", want, got.GetStage(), got.GetStatus())
	}
	if got.OutputFileId != job.outputID {
		t.Fatal("父任务的输出文件 ID 应始终指向整份转写稿")
	}
	ended := want == model.StatusCompleted || want == model.StatusFailed
	if (got.FinishedAt != nil) != ended {
		t.Fatalf("merge/%s 的结束时间不正确: %v", want, got.FinishedAt)
	}
	return got
}
