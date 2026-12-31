package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/justyura/vox/03_taskService/internal/meta"
	"github.com/justyura/vox/03_taskService/internal/model"
)

// Feature: 任务状态机 — 转写任务先转码，再按音频长短派到 short 或 long 队列，最后完成

// Scenario: 60 秒的音频走完全部阶段：transcode → transcribe-short → completed
func TestShortAudio(t *testing.T) {
	// Given: 门槛 300 秒；数据库、02、队列都是假的
	store := newFakeStore()
	files := newFakeFiles()
	queue := &fakeQueue{}
	ts := NewTaskServer(store, files, queue, 300)
	ctx := context.Background()

	// When: 建一个转写任务
	// Then: 派到 transcode 队列，stage transcode，状态 dispatched
	taskID, err := ts.CreateTask(ctx, uuid.New(), uuid.New(), "transcribe", "en")
	if err != nil {
		t.Fatalf("CreateTask 出错: %v", err)
	}
	if !sameList(queue.sentTo, []string{"transcode"}) {
		t.Fatalf("建任务: 派发到 %v, 想要 [transcode]", queue.sentTo)
	}
	task := store.tasks[taskID]
	if task.Stage != "transcode" || task.Status != model.StatusDispatched {
		t.Errorf("建任务: stage=%s status=%s, 想要 transcode / dispatched", task.Stage, task.Status)
	}

	// When: 转码完成，输出是 60 秒的 wav
	// Then: 派到 transcribe-short，stage 跟着变，状态 dispatched
	files.completeSize = 32000 * 60
	if err := ts.ReportStage(ctx, taskID, "transcode", model.StatusCompleted); err != nil {
		t.Fatalf("转码完成 ReportStage 出错: %v", err)
	}
	if !sameList(queue.sentTo, []string{"transcode", "transcribe-short"}) {
		t.Fatalf("转码完成: 派发记录 %v, 想要 [transcode transcribe-short]", queue.sentTo)
	}
	task = store.tasks[taskID]
	if task.Stage != "transcribe-short" || task.Status != model.StatusDispatched {
		t.Errorf("转码完成: stage=%s status=%s, 想要 transcribe-short / dispatched", task.Stage, task.Status)
	}

	// When: 转写完成
	// Then: 任务 completed，不再派发
	if err := ts.ReportStage(ctx, taskID, "transcribe-short", model.StatusCompleted); err != nil {
		t.Fatalf("转写完成 ReportStage 出错: %v", err)
	}
	if store.tasks[taskID].Status != model.StatusCompleted {
		t.Errorf("转写完成: status=%s, 想要 completed", store.tasks[taskID].Status)
	}
	if len(queue.sentTo) != 2 {
		t.Errorf("转写完成: 又派发了，记录 %v", queue.sentTo)
	}
}

// Scenario: 600 秒的音频转码完以后去 transcribe-long
func TestLongAudio(t *testing.T) {
	// Given: 门槛 300 秒，已经建好一个转写任务
	store := newFakeStore()
	files := newFakeFiles()
	queue := &fakeQueue{}
	ts := NewTaskServer(store, files, queue, 300)
	ctx := context.Background()

	taskID, err := ts.CreateTask(ctx, uuid.New(), uuid.New(), "transcribe", "en")
	if err != nil {
		t.Fatalf("CreateTask 出错: %v", err)
	}

	// When: 转码完成，输出是 600 秒的 wav
	files.completeSize = 32000 * 600
	if err := ts.ReportStage(ctx, taskID, "transcode", model.StatusCompleted); err != nil {
		t.Fatalf("ReportStage 出错: %v", err)
	}

	// Then: 第二站是 transcribe-long
	if !sameList(queue.sentTo, []string{"transcode", "transcribe-long"}) {
		t.Errorf("派发记录 %v, 想要 [transcode transcribe-long]", queue.sentTo)
	}
}

// Scenario: 任务已经完成，又收到一条迟到的 processing，状态还是 completed
func TestReportStage_LateProcessing(t *testing.T) {
	// Given: 一个已经完成的任务
	store := newFakeStore()
	ts := NewTaskServer(store, newFakeFiles(), &fakeQueue{}, 300)
	taskID := uuid.New()
	store.tasks[taskID] = model.Task{TaskID: taskID, Stage: "transcribe-short", Status: model.StatusCompleted}

	// When: 队列把同一条消息又发了一次，worker 汇报 processing
	err := ts.ReportStage(context.Background(), taskID, "transcribe-short", model.StatusProcessing)

	// Then: 不报错，状态还是 completed
	if err != nil {
		t.Errorf("ReportStage 出错: %v", err)
	}
	if got := store.tasks[taskID].Status; got != model.StatusCompleted {
		t.Errorf("状态是 %s, 想要 completed", got)
	}
}

// Scenario: 转写还在处理，迟到的转码完成上报不能把整个任务标成 completed
func TestReportStage_LateTranscodeCompletion(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	files := newFakeFiles()
	ts := NewTaskServer(store, files, &fakeQueue{}, 300)
	taskID := uuid.New()
	store.tasks[taskID] = model.Task{TaskID: taskID, Stage: "transcode", Status: model.StatusProcessing}

	// Given: 转码已上报完成，任务进入转写阶段
	files.completeSize = 32000 * 600
	if err := ts.ReportStage(ctx, taskID, "transcode", model.StatusCompleted); err != nil {
		t.Fatalf("第一次转码完成上报出错：%v", err)
	}
	if got := store.tasks[taskID].Stage; got != "transcribe-long" {
		t.Fatalf("任务阶段是 %s，期望 transcribe-long", got)
	}

	// 转写已上传结果，自己的完成上报还没到 03
	if err := ts.ReportStage(ctx, taskID, "transcribe-long", model.StatusProcessing); err != nil {
		t.Fatalf("转写开始上报出错：%v", err)
	}
	files.completeSize = 128

	// When: 转码 Worker 重发了第一条完成上报
	if err := ts.ReportStage(ctx, taskID, "transcode", model.StatusCompleted); err != nil {
		t.Fatalf("重复的转码完成上报出错：%v", err)
	}

	// Then: 任务保持 processing，直到转写 Worker 自己上报完成
	if got := store.tasks[taskID].Status; got != model.StatusProcessing {
		t.Fatalf("任务状态是 %s，期望保持 processing", got)
	}
	if err := ts.ReportStage(ctx, taskID, "transcribe-long", model.StatusCompleted); err != nil {
		t.Fatalf("转写完成上报出错：%v", err)
	}
	if got := store.tasks[taskID].Status; got != model.StatusCompleted {
		t.Errorf("任务状态是 %s，期望 completed", got)
	}
}

// Scenario: 建任务时 RabbitMQ 挂了，任务发不出去，状态变成 failed
func TestCreateTask_QueueDown(t *testing.T) {
	// Given: 队列挂了
	store := newFakeStore()
	queue := &fakeQueue{err: errors.New("rabbitmq down")}
	ts := NewTaskServer(store, newFakeFiles(), queue, 300)

	// When: 建一个转写任务
	taskID, err := ts.CreateTask(context.Background(), uuid.New(), uuid.New(), "transcribe", "en")

	// Then: 返回队列的错误，状态是 failed
	if !errors.Is(err, queue.err) {
		t.Errorf("CreateTask: 得到错误 %v, 想要 %v", err, queue.err)
	}
	if got := store.tasks[taskID].Status; got != model.StatusFailed {
		t.Errorf("状态是 %s, 想要 failed", got)
	}
}

// Scenario: 任务刚发出去，worker 马上就汇报失败，状态要留在 failed
func TestCreateTask_FastWorker(t *testing.T) {
	// Given: 一个动作特别快的 worker
	store := newFakeStore()
	ts := NewTaskServer(store, newFakeFiles(), &fastWorker{store: store}, 300)

	// When: 建一个转写任务
	taskID, err := ts.CreateTask(context.Background(), uuid.New(), uuid.New(), "transcribe", "en")
	if err != nil {
		t.Fatalf("CreateTask 出错: %v", err)
	}

	// Then: 状态是 worker 汇报的 failed，没有被盖掉
	if got := store.tasks[taskID].Status; got != model.StatusFailed {
		t.Errorf("状态是 %s, 想要 failed", got)
	}
}

// Scenario: 转码完成后 RabbitMQ 挂了，转写任务发不出去，状态变成 failed
func TestReportStage_QueueDown(t *testing.T) {
	// Given: 任务正在转码，这时队列挂了
	store := newFakeStore()
	queue := &fakeQueue{err: errors.New("rabbitmq down")}
	ts := NewTaskServer(store, newFakeFiles(), queue, 300)
	taskID := uuid.New()
	store.tasks[taskID] = model.Task{TaskID: taskID, Stage: "transcode", Status: model.StatusProcessing}

	// When: 转码完成，要派发转写
	err := ts.ReportStage(context.Background(), taskID, "transcode", model.StatusCompleted)

	// Then: 返回队列的错误，状态是 failed
	if !errors.Is(err, queue.err) {
		t.Errorf("ReportStage: 得到错误 %v, 想要 %v", err, queue.err)
	}
	if got := store.tasks[taskID].Status; got != model.StatusFailed {
		t.Errorf("状态是 %s, 想要 failed", got)
	}
}

// Scenario: 文件的任务还在跑，不让删，什么都不能少
func TestDeleteByInput_TaskRunning(t *testing.T) {
	// Given: 同一个文件有两个任务，一个完成了，一个还在跑
	store := newFakeStore()
	files := newFakeFiles()
	ts := NewTaskServer(store, files, &fakeQueue{}, 300)
	user := uuid.New()
	input := uuid.New()
	done := uuid.New()
	running := uuid.New()
	store.tasks[done] = model.Task{TaskID: done, UserID: user, InputFileID: input, OutputFileID: uuid.New(), Status: model.StatusCompleted}
	store.tasks[running] = model.Task{TaskID: running, UserID: user, InputFileID: input, OutputFileID: uuid.New(), Status: model.StatusProcessing}

	// When: 用户删除这个文件的任务
	err := ts.DeleteByInput(context.Background(), user, input)

	// Then: 告诉用户任务还在跑；结果文件和任务记录都还在
	if !errors.Is(err, ErrTaskActive) {
		t.Errorf("DeleteByInput: 得到错误 %v, 想要 ErrTaskActive", err)
	}
	if len(files.deleted) != 0 {
		t.Errorf("删掉了文件 %v, 想要一个都不删", files.deleted)
	}
	if len(store.tasks) != 2 {
		t.Errorf("还剩 %d 个任务, 想要 2 个", len(store.tasks))
	}
}

// Scenario: 任务已经完成，删除时转码文件、转写结果、任务记录一起删掉
func TestDeleteByInput_TaskDone(t *testing.T) {
	// Given: 一个完成的转写任务，它产生了两个文件：转码文件和转写结果
	store := newFakeStore()
	files := newFakeFiles()
	ts := NewTaskServer(store, files, &fakeQueue{}, 300)
	user := uuid.New()
	input := uuid.New()
	taskID := uuid.New()
	result := uuid.New()
	transcoded := uuid.New()
	store.tasks[taskID] = model.Task{
		TaskID: taskID, UserID: user, InputFileID: input, OutputFileID: result,
		TranscodedFileID: uuid.NullUUID{UUID: transcoded, Valid: true}, Status: model.StatusCompleted,
	}

	// When: 用户删除这个文件的任务
	if err := ts.DeleteByInput(context.Background(), user, input); err != nil {
		t.Fatalf("DeleteByInput 出错: %v", err)
	}

	// Then: 两个文件都删了，任务记录也没了
	if !sameList(files.deleted, []string{result.String(), transcoded.String()}) {
		t.Errorf("删掉的文件 %v, 想要 [%s %s]", files.deleted, result, transcoded)
	}
	if len(store.tasks) != 0 {
		t.Errorf("还剩 %d 个任务, 想要 0 个", len(store.tasks))
	}
}

// 工具函数

// fakeStore：用 map 代替 postgres
func (s *fakeStore) SegmentFileIDs(context.Context, uuid.UUID) ([]uuid.UUID, error) {
	panic("unexpected SegmentFileIDs")
}

func (s *fakeStore) FinishSegmentUploads(context.Context, uuid.UUID, []uuid.UUID, time.Time) (bool, error) {
	panic("unexpected FinishSegmentUploads")
}

func (s *fakeStore) PrepareSegments(context.Context, uuid.UUID, []model.Segment) (uuid.UUID, []model.SegmentUpload, error) {
	panic("unexpected PrepareSegments")
}

func (*fakeStore) DispatchNextSegment(context.Context, uuid.UUID, func(model.SegmentJob) error) (bool, error) {
	panic("unexpected DispatchNextSegment")
}

func (*fakeStore) DispatchMerge(context.Context, uuid.UUID, func(model.MergeJob) error) error {
	panic("unexpected DispatchMerge")
}

func (*fakeStore) UpdateMergeStatus(context.Context, uuid.UUID, string, meta.ConfirmMergeResult) error {
	panic("unexpected UpdateMergeStatus")
}

func (*fakeStore) GetSegmentState(context.Context, uuid.UUID) (model.SegmentState, error) {
	panic("unexpected GetSegmentState")
}

func (*fakeStore) UpdateSegmentStatus(context.Context, uuid.UUID, string, string) error {
	panic("unexpected UpdateSegmentStatus")
}

type fakeStore struct {
	tasks map[uuid.UUID]model.Task
}

func newFakeStore() *fakeStore {
	return &fakeStore{tasks: map[uuid.UUID]model.Task{}}
}

func (s *fakeStore) Create(ctx context.Context, t *model.Task) error {
	s.tasks[t.TaskID] = *t
	return nil
}

func (s *fakeStore) List(ctx context.Context, user uuid.UUID) ([]model.Task, error) {
	var out []model.Task
	for _, t := range s.tasks {
		if t.UserID == user {
			out = append(out, t)
		}
	}
	return out, nil
}

func (s *fakeStore) Get(ctx context.Context, taskID uuid.UUID) (model.Task, error) {
	return s.tasks[taskID], nil
}

func (s *fakeStore) UpdateStatus(ctx context.Context, taskID uuid.UUID, stage, status string, at time.Time) error {
	t := s.tasks[taskID]
	if t.Stage != stage || t.Status == model.StatusCompleted {
		return nil
	}
	t.Status = status
	s.tasks[taskID] = t
	return nil
}

// 和 postgres 的 SQL 一样：换 stage，旧的结果文件变成"转码文件"，记下新的结果文件，状态 dispatched
func (s *fakeStore) Advance(ctx context.Context, taskID uuid.UUID, fromStage, toStage string, outputFileID uuid.UUID, completedAt, dispatchedAt time.Time) (bool, error) {
	t := s.tasks[taskID]
	if t.Stage != fromStage || t.Status == model.StatusCompleted {
		return false, nil
	}
	t.Stage = toStage
	t.TranscodedFileID = uuid.NullUUID{UUID: t.OutputFileID, Valid: true}
	t.OutputFileID = outputFileID
	t.Status = model.StatusDispatched
	s.tasks[taskID] = t
	return true, nil
}

func (s *fakeStore) ListByInput(ctx context.Context, userID, inputFileID uuid.UUID) ([]model.Task, error) {
	var out []model.Task
	for _, t := range s.tasks {
		if t.UserID == userID && t.InputFileID == inputFileID {
			out = append(out, t)
		}
	}
	return out, nil
}

func (s *fakeStore) DeleteByInput(ctx context.Context, userID, inputFileID uuid.UUID) error {
	for id, t := range s.tasks {
		if t.UserID == userID && t.InputFileID == inputFileID {
			delete(s.tasks, id)
		}
	}
	return nil
}

// fakeFiles：假的 02 服务。completeSize 是"完成上传"时返回的文件大小，deleted 记下删了哪些文件
func (f *fakeFiles) SegmentUpload(context.Context, uuid.UUID, uuid.UUID, string) (string, error) {
	panic("unexpected SegmentUpload")
}

func (*fakeFiles) Download(context.Context, uuid.UUID, uuid.UUID) (string, error) {
	panic("unexpected Download")
}

type fakeFiles struct {
	completeSize int64
	deleted      []string
}

func newFakeFiles() *fakeFiles {
	return &fakeFiles{}
}

func (f *fakeFiles) Request(ctx context.Context, userID, inputFileID uuid.UUID, resultFileName string) (string, string, uuid.UUID, error) {
	return "https://oss.example/in/" + inputFileID.String(), "https://oss.example/out/" + resultFileName, uuid.New(), nil
}

func (f *fakeFiles) Complete(ctx context.Context, userID, fileID uuid.UUID) (int64, error) {
	return f.completeSize, nil
}

func (f *fakeFiles) Delete(ctx context.Context, userID, fileID uuid.UUID) error {
	f.deleted = append(f.deleted, fileID.String())
	return nil
}

// fakeQueue：假的 RabbitMQ，按顺序记下每次派发到哪个队列。err 不为空时派发失败
type fakeQueue struct {
	sentTo []string
	err    error
}

func (q *fakeQueue) Distribute(ctx context.Context, jobID uuid.UUID, inputURL, outputURL string, taskType string, language string) error {
	if q.err != nil {
		return q.err
	}
	q.sentTo = append(q.sentTo, taskType)
	return nil
}

func (*fakeQueue) Publish(context.Context, string, []byte) error {
	panic("unexpected Publish")
}

// fastWorker：任务一发出去，worker 立刻做失败了
type fastWorker struct {
	fakeQueue
	store *fakeStore
}

func (w *fastWorker) Distribute(ctx context.Context, jobID uuid.UUID, inputURL, outputURL string, taskType string, language string) error {
	return w.store.UpdateStatus(ctx, jobID, taskType, model.StatusFailed, time.Now())
}

// sameList 判断两个字符串列表是否完全一样（顺序也要一样）
func sameList(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
