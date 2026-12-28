//go:build integration

package meta_test

import (
	"context"
	"testing"
	"time"

	filepb "github.com/justyura/vox/02_fileService/proto"
	client "github.com/justyura/vox/03_taskService/internal/fileclient"
	"github.com/justyura/vox/03_taskService/internal/meta"
	"github.com/justyura/vox/03_taskService/internal/model"
	"github.com/justyura/vox/03_taskService/internal/service"
	taskpb "github.com/justyura/vox/03_taskService/proto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// 5 片都已派发，第 3 片最先完成。其余切片和父任务都还没完成。
func TestReportSegment_ThirdFinishesFirst(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	store := meta.NewTestPostgres(t, ctx)
	parent := newTranscodingTask(t, ctx, store)
	files := newSegmentFiles(parent)
	messages := dispatchFiveSegments(t, ctx, store, parent, files)
	third := messages[2]
	before := meta.ReadTestSegments(t, ctx, store, parent.TaskID)
	if len(before) != 5 || before[2].ID != third.id || before[2].Status != model.StatusDispatched {
		t.Fatal("上报前应能在数据库中找到已派发的第 3 片")
	}

	// 模拟 04 用消息里的切片 ID 和队列名向 03 上报完成。
	reports := newTaskClient(t, store, files)
	calls := files.callsToComplete
	_, err := reports.UpdateStatus(ctx, &taskpb.UpdateStatusRequest{
		TaskId: third.id.String(),
		Stage:  third.route,
		Status: model.StatusCompleted,
	})
	if err != nil {
		t.Fatalf("03 接收第 3 片的完成上报失败: %v", err)
	}

	if files.callsToComplete != calls+1 || !files.confirmed[before[2].ResultFileID.String()] {
		t.Error("03 应只向 02 确认第 3 片的转写结果文件")
	}
	after := meta.ReadTestSegments(t, ctx, store, parent.TaskID)
	if len(after) != len(before) {
		t.Fatalf("上报后切片数量从 %d 变为 %d", len(before), len(after))
	}
	for i, want := range before {
		if i == 2 {
			want.Status = model.StatusCompleted
		}
		if after[i] != want {
			t.Errorf("第 %d 片上报后为 %+v，期望 %+v", i+1, after[i], want)
		}
	}

	current, err := store.Get(ctx, parent.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if !current.Active() || current.FinishedAt != nil {
		t.Errorf("还有 4 片未完成，父任务不应结束，实际状态为 %s", current.Status)
	}
}

// 04 先报 processing。结果文件缺失时要能重试，完成后迟到的消息不能改回旧状态。
func TestReportSegment_Retry(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	store := meta.NewTestPostgres(t, ctx)
	parent := newTranscodingTask(t, ctx, store)
	files := newSegmentFiles(parent)
	messages := dispatchFiveSegments(t, ctx, store, parent, files)
	reports := newTaskClient(t, store, files)
	first := messages[0]
	resultID := meta.ReadTestSegments(t, ctx, store, parent.TaskID)[0].ResultFileID.String()

	report := func(stage, state string) error {
		_, err := reports.UpdateStatus(ctx, &taskpb.UpdateStatusRequest{
			TaskId: first.id.String(), Stage: stage, Status: state,
		})
		return err
	}
	checkStatus := func(want string) {
		t.Helper()
		got := meta.ReadTestSegments(t, ctx, store, parent.TaskID)[0].Status
		if got != want {
			t.Fatalf("第 1 片状态为 %s，期望 %s", got, want)
		}
	}

	calls := files.callsToComplete
	if err := report("transcode", model.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	checkStatus(model.StatusDispatched)
	if err := report(first.route, model.StatusProcessing); err != nil {
		t.Fatal(err)
	}
	checkStatus(model.StatusProcessing)
	if files.callsToComplete != calls {
		t.Fatal("收到过期阶段或 processing 上报时不应确认结果文件")
	}

	files.missing = resultID
	if err := report(first.route, model.StatusCompleted); status.Code(err) != codes.FailedPrecondition || !files.checkedMissing {
		t.Fatalf("02 找不到结果文件时应拒绝完成，得到 %v", err)
	}
	checkStatus(model.StatusProcessing)
	files.missing = ""

	files.empty = resultID
	if err := report(first.route, model.StatusCompleted); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("空文件不能作为转写结果，得到 %v", err)
	}
	checkStatus(model.StatusProcessing)
	files.empty = ""

	if err := report(first.route, model.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	checkStatus(model.StatusCompleted)

	calls = files.callsToComplete
	for _, state := range []string{model.StatusCompleted, model.StatusProcessing, model.StatusFailed} {
		if err := report(first.route, state); err != nil {
			t.Fatal(err)
		}
		checkStatus(model.StatusCompleted)
	}
	if files.callsToComplete != calls {
		t.Error("已完成的切片不应重复确认结果文件")
	}
}

func TestReportSegment_Failed(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	store := meta.NewTestPostgres(t, ctx)
	parent := newTranscodingTask(t, ctx, store)
	files := newSegmentFiles(parent)
	messages := dispatchFiveSegments(t, ctx, store, parent, files)
	reports := newTaskClient(t, store, files)

	calls := files.callsToComplete
	_, err := reports.UpdateStatus(ctx, &taskpb.UpdateStatusRequest{
		TaskId: messages[0].id.String(),
		Stage:  messages[0].route,
		Status: model.StatusFailed,
	})
	if err != nil {
		t.Fatal(err)
	}
	if files.callsToComplete != calls {
		t.Error("转写失败时不应向 02 确认结果文件")
	}
	parts := meta.ReadTestSegments(t, ctx, store, parent.TaskID)
	if parts[0].Status != model.StatusFailed {
		t.Errorf("第 1 片应为 failed，得到 %s", parts[0].Status)
	}
	checkTaskStage(t, ctx, store, parent, "transcribe-long", model.StatusPending)

	// 即使其余 4 片全部成功，第 1 片失败仍然会阻止合并。
	for _, msg := range messages[1:] {
		if err := reportCompleted(ctx, reports, msg); err != nil {
			t.Fatal(err)
		}
	}
	checkTaskStage(t, ctx, store, parent, "transcribe-long", model.StatusPending)
}

func reportCompleted(ctx context.Context, reports taskpb.TaskManagerClient, msg segmentMessage) error {
	_, err := reports.UpdateStatus(ctx, &taskpb.UpdateStatusRequest{
		TaskId: msg.id.String(), Stage: msg.route, Status: model.StatusCompleted,
	})
	return err
}

func dispatchFiveSegments(t *testing.T, ctx context.Context, store meta.Store, parent *model.Task, files *segmentFiles) []segmentMessage {
	t.Helper()
	queue := &segmentQueue{}
	tasks := service.NewTaskServer(store, client.NewGRPCClient(files), queue, 300)
	prepareFiveSegments(t, ctx, tasks, parent.TaskID)
	if err := tasks.CompleteSegments(ctx, parent.TaskID); err != nil {
		t.Fatal(err)
	}
	if err := tasks.DispatchSegments(ctx, parent.TaskID); err != nil {
		t.Fatal(err)
	}
	if len(queue.sent) != 5 {
		t.Fatalf("应派发 5 片，实际派发 %d 片", len(queue.sent))
	}
	return queue.sent
}

// 模拟 02 只给已经确认上传的音频签发下载地址。
func (f *segmentFiles) Download(_ context.Context, req *filepb.DownloadRequest, _ ...grpc.CallOption) (*filepb.DownloadReply, error) {
	if req.UserId != f.owner || !f.confirmed[req.FileId] {
		return nil, status.Error(codes.NotFound, "unknown segment file")
	}
	return &filepb.DownloadReply{DownloadUrl: "https://download.invalid/" + req.FileId}, nil
}
