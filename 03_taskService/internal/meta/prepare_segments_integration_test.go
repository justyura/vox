//go:build integration

package meta_test

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	filepb "github.com/justyura/vox/02_fileService/proto"
	client "github.com/justyura/vox/03_taskService/internal/fileclient"
	"github.com/justyura/vox/03_taskService/internal/grpcserver"
	"github.com/justyura/vox/03_taskService/internal/meta"
	"github.com/justyura/vox/03_taskService/internal/model"
	"github.com/justyura/vox/03_taskService/internal/service"
	taskpb "github.com/justyura/vox/03_taskService/proto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

// 06 没收到第一次响应。重试可以刷新上传地址，但必须指向原来的文件。
func TestPrepareSegments_Retry(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	store := meta.NewTestPostgres(t, ctx)
	parent := &model.Task{
		TaskID: uuid.New(), UserID: uuid.New(), InputFileID: uuid.New(), OutputFileID: uuid.New(),
		Type: "transcribe", Stage: "transcode", Status: model.StatusProcessing,
	}
	if err := store.Create(ctx, parent); err != nil {
		t.Fatal(err)
	}
	files := &uploadFiles{owner: parent.UserID.String(), names: make(map[string]string)}
	tasks := newTaskClient(t, store, files)
	req := &taskpb.PrepareSegmentsRequest{
		TaskId: parent.TaskID.String(),
		Segments: []*taskpb.SegmentRange{
			{Index: 0, StartMs: 0, EndMs: 122000},
			{Index: 1, StartMs: 118000, EndMs: 240000},
		},
	}
	prepare := func() []*taskpb.SegmentUpload {
		t.Helper()
		resp, err := tasks.PrepareSegments(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if len(resp.GetSegments()) != 2 {
			t.Fatalf("期望返回两个切片，得到 %d 个", len(resp.GetSegments()))
		}
		for i, part := range resp.Segments {
			if part.GetIndex() != int32(i) || part.GetSegmentId() == "" || part.GetFileId() == "" || part.GetUploadUrl() == "" {
				t.Fatalf("切片 %d 编号错误或上传信息不完整", i)
			}
		}
		if resp.Segments[0].SegmentId == resp.Segments[1].SegmentId || resp.Segments[0].FileId == resp.Segments[1].FileId {
			t.Fatal("两个切片共用了子任务或文件")
		}
		return resp.Segments
	}
	first := prepare()
	retry := prepare()
	for i, part := range first {
		if retry[i].SegmentId != part.SegmentId || retry[i].FileId != part.FileId {
			t.Errorf("切片 %d 重试后子任务 ID 或文件 ID 发生变化", i)
		}
	}
	if len(files.names) != 2 {
		t.Errorf("两次请求共创建了 %d 个文件，期望 2 个", len(files.names))
	}
	if files.calls != 4 {
		t.Errorf("两次请求应签发 4 个上传地址，实际 %d 个", files.calls)
	}

	// 同一任务不能用新的时间范围覆盖已经申请过上传地址的切片。
	req.Segments[0].EndMs = 123000
	if _, err := tasks.PrepareSegments(ctx, req); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("切点变化应返回 FailedPrecondition，得到 %v", err)
	}
	if files.calls != 4 {
		t.Error("拒绝新切点后不应申请上传地址")
	}
}

// 模拟 02 根据预分配的文件 ID 重新签名，分别统计文件数与签名次数。
type uploadFiles struct {
	filepb.FileManagerClient
	owner string
	names map[string]string
	calls int
}

func (f *uploadFiles) Upload(_ context.Context, req *filepb.UploadRequest, _ ...grpc.CallOption) (*filepb.UploadReply, error) {
	f.calls++
	id := req.SegmentFileId
	if id == "" || req.UserId != f.owner || req.Filename == "" {
		return nil, status.Error(codes.InvalidArgument, "invalid segment upload")
	}
	if name, ok := f.names[id]; ok && name != req.Filename {
		return nil, status.Error(codes.FailedPrecondition, "name changed")
	}
	f.names[id] = req.Filename
	return &filepb.UploadReply{FileId: id, UploadUrl: "https://upload.invalid/" + id}, nil
}

func newTaskClient(t *testing.T, store meta.Store, files filepb.FileManagerClient) taskpb.TaskManagerClient {
	t.Helper()
	ts := service.NewTaskServer(store, client.NewGRPCClient(files), nil, 300)
	listener := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	taskpb.RegisterTaskManagerServer(srv, grpcserver.New(ts))
	go srv.Serve(listener)
	t.Cleanup(srv.Stop)
	conn, err := grpc.NewClient("passthrough:///tasks",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return listener.DialContext(ctx)
		}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return taskpb.NewTaskManagerClient(conn)
}
