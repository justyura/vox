//go:build integration

package meta_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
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
	for _, tc := range []struct {
		name      string
		missing   bool
		wantCode  codes.Code
		wantStage string
	}{
		{"缺一片时保留转码阶段", true, codes.FailedPrecondition, "transcode"},
		{"全部确认后进入转写阶段", false, codes.OK, "transcribe-long"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := &model.Task{
				TaskID: uuid.New(), UserID: uuid.New(), InputFileID: uuid.New(), OutputFileID: uuid.New(),
				Type: "transcribe", Stage: "transcode", Status: model.StatusProcessing,
			}
			if err := store.Create(ctx, parent); err != nil {
				t.Fatal(err)
			}
			files := &segmentFiles{
				uploadFiles: uploadFiles{owner: parent.UserID.String(), names: make(map[string]string)},
				confirmed:   make(map[string]bool),
			}
			tasks := newTaskClient(t, store, files)
			id := parent.TaskID.String()
			confirm := &taskpb.CompleteSegmentsRequest{TaskId: id}
			if _, err := tasks.CompleteSegments(ctx, confirm); status.Code(err) != codes.FailedPrecondition {
				t.Fatalf("没有切片时不应推进父任务，得到 %v", err)
			}
			prepared, err := tasks.PrepareSegments(ctx, &taskpb.PrepareSegmentsRequest{
				TaskId: id,
				Segments: []*taskpb.SegmentRange{
					{Index: 0, StartMs: 0, EndMs: 122000},
					{Index: 1, StartMs: 118000, EndMs: 240000},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(prepared.Segments) != 2 {
				t.Fatalf("期望准备两个切片，得到 %d 个", len(prepared.Segments))
			}
			if tc.missing {
				files.missing = prepared.Segments[1].FileId
			}

			_, err = tasks.CompleteSegments(ctx, confirm)
			if status.Code(err) != tc.wantCode {
				t.Fatalf("期望 %s，得到 %v", tc.wantCode, err)
			}
			got, err := store.Get(ctx, parent.TaskID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Stage != tc.wantStage || !got.Active() {
				t.Errorf("期望父任务仍在执行，阶段为 %s，实际 %s/%s", tc.wantStage, got.Stage, got.Status)
			}
			if tc.missing {
				if !files.checkedMissing {
					t.Error("没有向 02 核实缺失的切片")
				}
				files.missing = ""
				if _, err := tasks.CompleteSegments(ctx, confirm); err != nil {
					t.Fatalf("补传后重试失败: %v", err)
				}
			}
			got, err = store.Get(ctx, parent.TaskID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Stage != "transcribe-long" || got.Status != model.StatusPending {
				t.Fatalf("确认后应等待派发，实际为 %s/%s", got.Stage, got.Status)
			}
			calls := files.callsToComplete
			if _, err := tasks.CompleteSegments(ctx, confirm); err != nil {
				t.Fatalf("重复确认失败: %v", err)
			}
			if files.callsToComplete != calls {
				t.Error("已推进的父任务不应再次确认文件")
			}
			for _, part := range prepared.Segments {
				if !files.confirmed[part.FileId] {
					t.Errorf("切片 %d 未经 02 确认", part.Index)
				}
			}
		})
	}
}

type segmentFiles struct {
	uploadFiles
	missing         string
	checkedMissing  bool
	callsToComplete int
	confirmed       map[string]bool
}

func (f *segmentFiles) CompleteUpload(_ context.Context, req *filepb.CompleteUploadRequest, _ ...grpc.CallOption) (*filepb.CompleteUploadReply, error) {
	f.callsToComplete++
	if req.UserId != f.owner || f.names[req.FileId] == "" {
		return nil, status.Error(codes.NotFound, "unknown segment file")
	}
	if req.FileId == f.missing {
		f.checkedMissing = true
		return nil, status.Error(codes.FailedPrecondition, "upload incomplete")
	}
	f.confirmed[req.FileId] = true
	return &filepb.CompleteUploadReply{Size: 3904078}, nil
}
