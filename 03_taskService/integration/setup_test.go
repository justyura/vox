//go:build integration

package integration_test

import (
	"context"
	"errors"
	"net"
	"sync"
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

// 同一测试的子场景共享临时数据库，但每次 newJob 都创建独立的父任务、文件和队列。
func testDB(t *testing.T) *meta.Postgres {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	return meta.NewTestPostgres(t, ctx)
}

// job 代表一份录音。03 和数据库是真的；02 与 RabbitMQ 只记录请求，不传输文件。
type job struct {
	ctx    context.Context
	db     *meta.Postgres
	parent model.Task
	parts  []*taskpb.SegmentUpload
	files  *fakeFiles
	queue  *fakeQueue
	tasks  *service.TaskServer
	rpc    taskpb.TaskManagerClient
}

// 从 06 正在转码开始。父任务已经在 02 预留了结果文件，切片路径会在合并时复用它。
func newJob(t *testing.T, db *meta.Postgres) *job {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	parent := model.Task{
		TaskID: uuid.New(), UserID: uuid.New(), InputFileID: uuid.New(), OutputFileID: uuid.New(),
		Type: "transcribe", Stage: "transcode", Status: model.StatusProcessing, Language: "zh",
	}
	if err := db.Create(ctx, &parent); err != nil {
		t.Fatal(err)
	}
	files := &fakeFiles{
		owner: parent.UserID.String(), confirmed: make(map[string]bool),
		names: map[string]string{parent.OutputFileID.String(): "result-" + parent.TaskID.String()},
	}
	j := &job{ctx: ctx, db: db, parent: parent, files: files, queue: &fakeQueue{}}
	j.tasks = j.newServer(j.queue)
	j.rpc = taskClient(t, j.tasks)
	return j
}

func (j *job) newServer(queue *fakeQueue) *service.TaskServer {
	return service.NewTaskServer(j.db, client.NewGRPCClient(j.files), queue, 300)
}

// 通过进程内 gRPC 走和 06、04 一样的入口，不依赖本机正在运行的服务。
func taskClient(t *testing.T, tasks *service.TaskServer) taskpb.TaskManagerClient {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	taskpb.RegisterTaskManagerServer(srv, grpcserver.New(tasks))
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

func (j *job) checkParent(t *testing.T, stage, state string) {
	t.Helper()
	got, err := j.db.Get(j.ctx, j.parent.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Stage != stage || got.Status != state {
		t.Fatalf("父任务应为 %s/%s，实际 %s/%s", stage, state, got.Stage, got.Status)
	}
	if got.OutputFileID != j.parent.OutputFileID || (got.Active() && got.FinishedAt != nil) {
		t.Fatal("切片处理不能更换父任务结果文件或提前写入结束时间")
	}
}

// 按切片编号读数据库，不用发出的消息推断数据库是否更新成功。
func (j *job) storedParts(t *testing.T) []meta.StoredSegment {
	t.Helper()
	parts := meta.ReadTestSegments(t, j.ctx, j.db, j.parent.TaskID)
	if len(parts) != len(j.parts) {
		t.Fatalf("应有 %d 个切片，数据库中有 %d 个", len(j.parts), len(parts))
	}
	return parts
}

// 两个请求从同一起点出发；等待两边返回后再读数据库和计数器。
func runTogether(t *testing.T, first, second func() error) {
	t.Helper()
	start := make(chan struct{})
	errs := make(chan error, 2)
	for _, request := range []func() error{first, second} {
		go func() {
			<-start
			errs <- request()
		}()
	}
	close(start)
	for range 2 {
		if err := <-errs; err != nil {
			t.Errorf("并发请求失败: %v", err)
		}
	}
}

// 模拟 02：默认已上传。missing 和 empty 分别模拟对象不存在和大小为零。
type fakeFiles struct {
	filepb.FileManagerClient
	mu              sync.Mutex
	owner           string
	names           map[string]string
	confirmed       map[string]bool
	missing, empty  string
	checkedMissing  bool
	callsToComplete int
	links           linkCounts
}

type linkCounts struct{ uploads, downloads int }

func (f *fakeFiles) Upload(_ context.Context, req *filepb.UploadRequest, _ ...grpc.CallOption) (*filepb.UploadReply, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.links.uploads++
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

func (f *fakeFiles) CompleteUpload(_ context.Context, req *filepb.CompleteUploadRequest, _ ...grpc.CallOption) (*filepb.CompleteUploadReply, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.callsToComplete++
	if req.UserId != f.owner || f.names[req.FileId] == "" {
		return nil, status.Error(codes.NotFound, "unknown file")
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

func (f *fakeFiles) Download(_ context.Context, req *filepb.DownloadRequest, _ ...grpc.CallOption) (*filepb.DownloadReply, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.links.downloads++
	if req.UserId != f.owner || !f.confirmed[req.FileId] {
		return nil, status.Error(codes.NotFound, "file not confirmed")
	}
	return &filepb.DownloadReply{DownloadUrl: "https://download.invalid/" + req.FileId}, nil
}

// 模拟 RabbitMQ：区分尝试发送、已发出的切片和已发出的合并消息。
type fakeQueue struct {
	attempts     []uuid.UUID
	sent         []segmentMessage
	failAt       int
	failedOutput string
	merges       []publication
	publishErr   error
}

type segmentMessage struct {
	id                             uuid.UUID
	input, output, route, language string
}

type publication struct {
	route string
	body  []byte
}

func (q *fakeQueue) Distribute(_ context.Context, id uuid.UUID, input, output, route, language string) error {
	q.attempts = append(q.attempts, id)
	if len(q.attempts) == q.failAt {
		q.failedOutput = output
		return errors.New("模拟 RabbitMQ 发送失败")
	}
	q.sent = append(q.sent, segmentMessage{id, input, output, route, language})
	return nil
}

func (q *fakeQueue) Publish(_ context.Context, route string, body []byte) error {
	if q.publishErr != nil {
		return q.publishErr
	}
	q.merges = append(q.merges, publication{route: route, body: body})
	return nil
}
