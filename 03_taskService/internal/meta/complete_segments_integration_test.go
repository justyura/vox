//go:build integration

package meta_test

import (
	"context"
	"sync"
	"testing"
	"time"

	filepb "github.com/justyura/vox/02_fileService/proto"
	"github.com/justyura/vox/03_taskService/internal/meta"
	"github.com/justyura/vox/03_taskService/internal/model"
	taskpb "github.com/justyura/vox/03_taskService/proto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// 06 只上报父任务 ID，03 必须按数据库中的清单向 02 确认所有切片。
func TestCompleteSegments(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	store := meta.NewTestPostgres(t, ctx)

	t.Run("缺一片时保留转码阶段，补传后进入转写", func(t *testing.T) {
		parent := newTranscodingTask(t, ctx, store)
		files := newSegmentFiles(parent)
		tasks := newTaskClient(t, store, files)
		req := &taskpb.CompleteSegmentsRequest{TaskId: parent.TaskID.String()}
		_, err := tasks.CompleteSegments(ctx, req)
		if status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("没有切片时不应推进父任务，得到 %v", err)
		}

		parts := prepareTwoSegments(t, ctx, tasks, parent.TaskID)
		files.missing = parts[1].FileId
		_, err = tasks.CompleteSegments(ctx, req)
		if status.Code(err) != codes.FailedPrecondition || !files.checkedMissing {
			t.Fatalf("应向 02 核实缺失的切片并拒绝确认，得到 %v", err)
		}
		checkTaskStage(t, ctx, store, parent, "transcode", model.StatusProcessing)
		files.missing = "" // 模拟 06 补传成功
		if _, err := tasks.CompleteSegments(ctx, req); err != nil {
			t.Fatal(err)
		}
		checkTaskStage(t, ctx, store, parent, "transcribe-long", model.StatusPending)
	})

	t.Run("全部确认后重复请求不会再次确认文件", func(t *testing.T) {
		parent := newTranscodingTask(t, ctx, store)
		files := newSegmentFiles(parent)
		tasks := newTaskClient(t, store, files)
		req := &taskpb.CompleteSegmentsRequest{TaskId: parent.TaskID.String()}
		parts := prepareTwoSegments(t, ctx, tasks, parent.TaskID)
		if _, err := tasks.CompleteSegments(ctx, req); err != nil {
			t.Fatal(err)
		}
		checkTaskStage(t, ctx, store, parent, "transcribe-long", model.StatusPending)
		for _, part := range parts {
			if !files.confirmed[part.FileId] {
				t.Errorf("切片 %d 未经 02 确认", part.Index)
			}
		}

		// 06 重试时，03 不应再向 02 确认文件。
		calls := files.callsToComplete
		if _, err := tasks.CompleteSegments(ctx, req); err != nil {
			t.Fatalf("重复确认失败: %v", err)
		}
		if files.callsToComplete != calls {
			t.Error("重复确认了文件")
		}
	})
}

func checkTaskStage(t *testing.T, ctx context.Context, store meta.Store, parent *model.Task, stage, state string) {
	t.Helper()
	got, err := store.Get(ctx, parent.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Stage != stage || got.Status != state {
		t.Fatalf("期望 %s/%s，实际为 %s/%s", stage, state, got.Stage, got.Status)
	}
}

type segmentFiles struct {
	uploadFiles
	mu              sync.Mutex
	missing         string
	empty           string
	checkedMissing  bool
	callsToComplete int
	confirmed       map[string]bool
}

func newSegmentFiles(parent *model.Task) *segmentFiles {
	return &segmentFiles{
		uploadFiles: uploadFiles{owner: parent.UserID.String(), names: make(map[string]string)},
		confirmed:   make(map[string]bool),
	}
}

func (f *segmentFiles) CompleteUpload(_ context.Context, req *filepb.CompleteUploadRequest, _ ...grpc.CallOption) (*filepb.CompleteUploadReply, error) {
	// 多个 04 可以同时确认各自的结果文件。
	f.mu.Lock()
	defer f.mu.Unlock()
	f.callsToComplete++
	if req.UserId != f.owner || f.names[req.FileId] == "" {
		return nil, status.Error(codes.NotFound, "unknown segment file")
	}
	if req.FileId == f.missing {
		f.checkedMissing = true
		return nil, status.Error(codes.FailedPrecondition, "upload incomplete")
	}
	if req.FileId == f.empty {
		return &filepb.CompleteUploadReply{Size: 0}, nil
	}
	f.confirmed[req.FileId] = true
	return &filepb.CompleteUploadReply{Size: 3904078}, nil
}
