package grpcserver

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	client "github.com/justyura/vox/03_taskService/internal/fileclient"
	"github.com/justyura/vox/03_taskService/internal/meta"
	"github.com/justyura/vox/03_taskService/internal/model"
	"github.com/justyura/vox/03_taskService/internal/service"
	taskpb "github.com/justyura/vox/03_taskService/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Feature: 03 用错误码告诉 01 为什么失败，01 再告诉用户

// Scenario: 查一个不存在的任务，返回 NotFound
func TestGetTask_NotFound(t *testing.T) {
	// Given: 数据库里没有任务
	gs := New(service.NewTaskServer(&fakeStore{}, nil, nil, 300))

	// When: 查一个任务
	_, err := gs.GetTask(context.Background(), &taskpb.GetTaskRequest{TaskId: uuid.New().String()})

	// Then: 任务不存在
	if got := status.Code(err); got != codes.NotFound {
		t.Errorf("GetTask: 错误码是 %s, 想要 NotFound", got)
	}
}

// Scenario: 要转写的文件不存在，02 说 NotFound，03 原样告诉 01
func TestCreateTask_FileNotFound(t *testing.T) {
	// Given: 02 里没有这个文件
	gs := New(service.NewTaskServer(&fakeStore{}, &fakeFiles{}, nil, 300))

	// When: 用这个文件建任务
	_, err := gs.CreateTask(context.Background(), &taskpb.CreateTaskRequest{
		UserId:      uuid.New().String(),
		InputFileId: uuid.New().String(),
		Type:        "transcribe",
	})

	// Then: 文件不存在
	if got := status.Code(err); got != codes.NotFound {
		t.Errorf("CreateTask: 错误码是 %s, 想要 NotFound", got)
	}
}

// Scenario: 不认识的任务类型，直接拒绝
func TestCreateTask_UnknownType(t *testing.T) {
	// Given: 一个正常的 03
	gs := New(service.NewTaskServer(&fakeStore{}, &fakeFiles{}, nil, 300))

	// When: 建一个类型是 abc 的任务
	_, err := gs.CreateTask(context.Background(), &taskpb.CreateTaskRequest{
		UserId:      uuid.New().String(),
		InputFileId: uuid.New().String(),
		Type:        "abc",
	})

	// Then: 类型不对
	if got := status.Code(err); got != codes.InvalidArgument {
		t.Errorf("CreateTask: 错误码是 %s, 想要 InvalidArgument", got)
	}
}

// Scenario: ID 格式不对，返回 InvalidArgument
func TestInvalidID(t *testing.T) {
	// Given: 一个正常的 03
	gs := New(service.NewTaskServer(&fakeStore{}, nil, nil, 300))
	ctx := context.Background()

	// When: 用 "abc" 当 ID 建任务、查任务、列任务、改状态
	_, createErr := gs.CreateTask(ctx, &taskpb.CreateTaskRequest{UserId: uuid.New().String(), InputFileId: "abc"})
	_, getErr := gs.GetTask(ctx, &taskpb.GetTaskRequest{TaskId: "abc"})
	_, listErr := gs.ListTasks(ctx, &taskpb.ListTasksRequest{UserId: "abc"})
	_, updateErr := gs.UpdateStatus(ctx, &taskpb.UpdateStatusRequest{TaskId: "abc", Status: model.StatusFailed})

	// Then: 都说 ID 格式不对
	for _, err := range []error{createErr, getErr, listErr, updateErr} {
		if got := status.Code(err); got != codes.InvalidArgument {
			t.Errorf("错误码是 %s, 想要 InvalidArgument, 错误: %v", got, err)
		}
	}
}

// Scenario: Worker 上报时没有提供阶段，返回 InvalidArgument
func TestUpdateStatus_MissingStage(t *testing.T) {
	gs := New(service.NewTaskServer(&fakeStore{}, nil, nil, 300))

	_, err := gs.UpdateStatus(context.Background(), &taskpb.UpdateStatusRequest{
		TaskId: uuid.New().String(),
		Status: model.StatusCompleted,
	})

	if got := status.Code(err); got != codes.InvalidArgument {
		t.Errorf("UpdateStatus: 错误码是 %s, 想要 InvalidArgument", got)
	}
}

// Scenario: 任务还在跑就删，返回 FailedPrecondition
func TestDeleteTasksByInput_TaskRunning(t *testing.T) {
	// Given: 这个文件有一个任务还在跑
	running := model.Task{TaskID: uuid.New(), Status: model.StatusProcessing}
	gs := New(service.NewTaskServer(&fakeStore{tasks: []model.Task{running}}, nil, nil, 300))

	// When: 删这个文件的任务
	_, err := gs.DeleteTasksByInput(context.Background(), &taskpb.DeleteTasksByInputRequest{
		UserId:      uuid.New().String(),
		InputFileId: uuid.New().String(),
	})

	// Then: 现在不能删
	if got := status.Code(err); got != codes.FailedPrecondition {
		t.Errorf("DeleteTasksByInput: 错误码是 %s, 想要 FailedPrecondition", got)
	}
}

// 工具函数

// fakeStore：假的数据库。Get 总是查不到，和 postgres 一样返回 pgx.ErrNoRows
type fakeStore struct {
	meta.Store
	tasks []model.Task
}

func (s *fakeStore) Get(ctx context.Context, taskID uuid.UUID) (model.Task, error) {
	return model.Task{}, pgx.ErrNoRows
}

func (s *fakeStore) ListByInput(ctx context.Context, userID, inputFileID uuid.UUID) ([]model.Task, error) {
	return s.tasks, nil
}

// fakeFiles：假的 02 服务，里面什么文件都没有
type fakeFiles struct {
	client.FileClient
}

func (f *fakeFiles) Request(ctx context.Context, userID, inputFileID uuid.UUID, resultFileName string) (string, string, uuid.UUID, error) {
	return "", "", uuid.Nil, status.Error(codes.NotFound, "file not found")
}
