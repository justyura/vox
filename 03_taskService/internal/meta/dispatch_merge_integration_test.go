//go:build integration

package meta_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	filepb "github.com/justyura/vox/02_fileService/proto"
	client "github.com/justyura/vox/03_taskService/internal/fileclient"
	"github.com/justyura/vox/03_taskService/internal/meta"
	"github.com/justyura/vox/03_taskService/internal/model"
	"github.com/justyura/vox/03_taskService/internal/service"
	"google.golang.org/grpc"
)

// 5 个转写子任务只产生 1 条合并消息，job_id 要换回父任务 ID。
func TestDispatchMerge(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	store := meta.NewTestPostgres(t, ctx)
	parent := newTranscodingTask(t, ctx, store)
	files := newSegmentFiles(parent)
	// CreateTask 已经在 02 登记了一个输出文件，切片路径没有向它上传整段 WAV。
	files.names[parent.OutputFileID.String()] = "result-" + parent.TaskID.String()
	transcribe := &segmentQueue{}
	tasks := service.NewTaskServer(store, client.NewGRPCClient(files), transcribe, 300)

	// 第一处切在静音，第二处重叠 4 秒。合并消息必须使用真实切点，不能按固定时长推算。
	plan := []model.Segment{
		{Index: 0, StartMS: 0, EndMS: 117_600},
		{Index: 1, StartMS: 117_600, EndMS: 242_000},
		{Index: 2, StartMS: 238_000, EndMS: 360_000},
		{Index: 3, StartMS: 360_000, EndMS: 480_000},
		{Index: 4, StartMS: 480_000, EndMS: 600_000},
	}
	if _, err := tasks.PrepareSegments(ctx, parent.TaskID, plan); err != nil {
		t.Fatal(err)
	}
	if err := tasks.CompleteSegments(ctx, parent.TaskID); err != nil {
		t.Fatal(err)
	}
	if err := tasks.DispatchSegments(ctx, parent.TaskID); err != nil {
		t.Fatal(err)
	}
	if len(transcribe.sent) != len(plan) {
		t.Fatalf("应先派发 5 片，实际为 %d 片", len(transcribe.sent))
	}

	// 先完成 4 片，缺第 2 片。此时不能申请读写地址，也不能派发合并。
	reports := newTaskClient(t, store, files)
	for _, number := range []int{3, 5, 1, 4} {
		if err := reportCompleted(ctx, reports, transcribe.sent[number-1]); err != nil {
			t.Fatal(err)
		}
	}
	links := &mergeFiles{segmentFiles: files}
	queue := &mergeQueue{}
	tasks = service.NewTaskServer(store, client.NewGRPCClient(links), queue, 300)
	uploads := files.calls
	if err := tasks.DispatchMerge(ctx, parent.TaskID); err == nil {
		t.Error("还缺第 2 片，应拒绝派发合并")
	}
	if links.downloads != 0 || files.calls != uploads || len(queue.published) != 0 || len(queue.sent) != 0 {
		t.Fatal("结果未收齐时不应申请读写地址或发送合并消息")
	}
	checkTaskStage(t, ctx, store, parent, "transcribe-long", model.StatusPending)

	// 最后一片到达。03 应把五份 JSON 的下载地址放在同一条消息里。
	if err := reportCompleted(ctx, reports, transcribe.sent[1]); err != nil {
		t.Fatal(err)
	}
	checkTaskStage(t, ctx, store, parent, "merge", model.StatusPending)
	parts := meta.ReadTestSegments(t, ctx, store, parent.TaskID)
	if err := tasks.DispatchMerge(ctx, parent.TaskID); err != nil {
		t.Fatal(err)
	}
	if links.downloads != 5 || files.calls != uploads+1 {
		t.Fatalf("应向 02 申请 5 个下载地址和 1 个上传地址，实际为 %d 和 %d", links.downloads, files.calls-uploads)
	}
	if len(queue.published) != 1 || len(queue.sent) != 0 {
		t.Fatalf("应只发送 1 条合并消息，实际合并 %d 条、普通消息 %d 条", len(queue.published), len(queue.sent))
	}
	if queue.published[0].route != "merge" {
		t.Errorf("合并消息应发往 merge，实际为 %q", queue.published[0].route)
	}
	current, err := store.Get(ctx, parent.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if current.Stage != "merge" || current.Status != model.StatusDispatched || current.FinishedAt != nil {
		t.Fatalf("派发后应为 merge/dispatched 且未结束，实际为 %s/%s，结束时间 %v", current.Stage, current.Status, current.FinishedAt)
	}
	checkMergeMessage(t, queue.published[0].body, current, plan, parts)

	// 即使换一个 03 实例，也应根据数据库判断已经派发过。
	tasks = service.NewTaskServer(store, client.NewGRPCClient(links), queue, 300)
	if err := tasks.DispatchMerge(ctx, parent.TaskID); err != nil {
		t.Fatalf("重复派发应安全返回: %v", err)
	}
	if len(queue.published) != 1 || len(queue.sent) != 0 || links.downloads != 5 || files.calls != uploads+1 {
		t.Error("重复派发不应重新签发地址或再发消息")
	}
	checkTaskStage(t, ctx, store, parent, "merge", model.StatusDispatched)
}

// 02 或队列明确返回错误时，保留等待合并状态。两个 03 同时重试只发出一条消息。
func TestDispatchMerge_Retry(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	store := meta.NewTestPostgres(t, ctx)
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

	queue := &mergeQueue{}
	tasks := service.NewTaskServer(store, client.NewGRPCClient(files), queue, 300)
	third := meta.ReadTestSegments(t, ctx, store, parent.TaskID)[2].ResultFileID.String()
	files.confirmed[third] = false
	if err := tasks.DispatchMerge(ctx, parent.TaskID); err == nil || len(queue.published) != 0 {
		t.Fatal("拿不到第 3 片的下载地址时不能发送残缺的合并消息")
	}
	checkTaskStage(t, ctx, store, parent, "merge", model.StatusPending)

	files.confirmed[third] = true
	queue.publishErr = errors.New("模拟 RabbitMQ 发送失败")
	if err := tasks.DispatchMerge(ctx, parent.TaskID); !errors.Is(err, queue.publishErr) {
		t.Fatalf("应返回队列发送错误，实际为 %v", err)
	}
	checkTaskStage(t, ctx, store, parent, "merge", model.StatusPending)

	// 两个实例只共享 PostgreSQL，分别记录自己发出的消息。
	var retries [2]mergeQueue
	start := make(chan struct{})
	errs := make(chan error, len(retries))
	for i := range retries {
		server := service.NewTaskServer(store, &dispatchFiles{owner: parent.UserID}, &retries[i], 300)
		go func() {
			<-start
			errs <- server.DispatchMerge(ctx, parent.TaskID)
		}()
	}
	close(start)
	for range retries {
		if err := <-errs; err != nil {
			t.Errorf("重试合并派发失败: %v", err)
		}
	}
	if sent := len(retries[0].published) + len(retries[1].published); sent != 1 {
		t.Fatalf("并发重试只应发出 1 条合并消息，实际 %d 条", sent)
	}
	checkTaskStage(t, ctx, store, parent, "merge", model.StatusDispatched)
}

// 按 04 MergeMessage 的 JSON 字段解码，不复用 03 的发送结构，避免两端字段名不一致。
func checkMergeMessage(t *testing.T, body []byte, parent model.Task, plan []model.Segment, parts []meta.StoredSegment) {
	t.Helper()
	var msg struct {
		JobID     uuid.UUID `json:"job_id"`
		OutputURL string    `json:"output_url"`
		Segments  []struct {
			Index     int    `json:"index"`
			StartMS   int64  `json:"start_ms"`
			EndMS     int64  `json:"end_ms"`
			ResultURL string `json:"result_url"`
		} `json:"segments"`
	}
	if err := json.Unmarshal(body, &msg); err != nil {
		t.Fatalf("合并消息不是有效 JSON: %v", err)
	}
	if msg.JobID != parent.TaskID || msg.OutputURL != "https://upload.invalid/"+parent.OutputFileID.String() {
		t.Error("合并消息应使用父任务 ID 和数据库中最终文件对应的上传地址")
	}
	if len(msg.Segments) != len(plan) || len(parts) != len(plan) {
		t.Fatalf("应有 5 片，消息中有 %d 片，数据库中有 %d 片", len(msg.Segments), len(parts))
	}
	for i, got := range msg.Segments {
		want := plan[i]
		if got.Index != want.Index || got.StartMS != want.StartMS || got.EndMS != want.EndMS {
			t.Errorf("第 %d 片编号或时间范围错误，期望 %+v", i+1, want)
		}
		if got.ResultURL != "https://download.invalid/"+parts[i].ResultFileID.String() {
			t.Errorf("第 %d 片必须指向该片的转写 JSON，不能是输入 WAV 或其他切片的结果", i+1)
		}
		if parent.OutputFileID == parts[i].ResultFileID {
			t.Errorf("最终文件不能覆盖第 %d 片的转写结果", i+1)
		}
	}
}

// 只记录合并阶段申请的下载地址，避免把前面转写用的 WAV 算进去。
type mergeFiles struct {
	*segmentFiles
	downloads int
}

func (f *mergeFiles) Download(ctx context.Context, req *filepb.DownloadRequest, opts ...grpc.CallOption) (*filepb.DownloadReply, error) {
	f.downloads++
	return f.segmentFiles.Download(ctx, req, opts...)
}

func (f *mergeFiles) Upload(ctx context.Context, req *filepb.UploadRequest, opts ...grpc.CallOption) (*filepb.UploadReply, error) {
	// 普通上传由 02 分配文件 ID；指定文件 ID 时仍按原来的文件名核对。
	if req.SegmentFileId == "" {
		req = &filepb.UploadRequest{UserId: req.UserId, Filename: req.Filename, SegmentFileId: uuid.NewString()}
	}
	return f.segmentFiles.Upload(ctx, req, opts...)
}

// 普通转写沿用 segmentQueue；合并消息包含多个输入，记录路由和完整消息体。
type mergeQueue struct {
	segmentQueue
	publishErr error
	published  []publication
}

type publication struct {
	route string
	body  []byte
}

func (q *mergeQueue) Publish(_ context.Context, route string, body []byte) error {
	if q.publishErr != nil {
		return q.publishErr
	}
	q.published = append(q.published, publication{route: route, body: body})
	return nil
}
