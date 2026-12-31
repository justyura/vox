package grpcserver

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/justyura/vox/03_taskService/internal/meta"
	"github.com/justyura/vox/03_taskService/internal/model"
	"github.com/justyura/vox/03_taskService/internal/service"
	taskpb "github.com/justyura/vox/03_taskService/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type GRPCServer struct {
	taskpb.UnimplementedTaskManagerServer
	ts *service.TaskServer
}

func New(ts *service.TaskServer) *GRPCServer {
	return &GRPCServer{
		ts: ts,
	}
}

func (gs *GRPCServer) CreateTask(ctx context.Context, req *taskpb.CreateTaskRequest) (*taskpb.CreateTaskResponse, error) {
	userID, err := uuid.Parse(req.UserId)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid user_id")
	}
	fileID, err := uuid.Parse(req.InputFileId)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid input_file_id")
	}
	// No worker handles other types: RabbitMQ would drop the message and the task would never end.
	if req.Type != "transcribe" {
		return nil, status.Error(codes.InvalidArgument, "unsupported task type")
	}

	taskID, err := gs.ts.CreateTask(ctx, userID, fileID, req.Type, req.Language)
	if err != nil {
		return nil, err
	}
	return &taskpb.CreateTaskResponse{TaskId: taskID.String()}, nil
}

func (gs *GRPCServer) ListTasks(ctx context.Context, req *taskpb.ListTasksRequest) (*taskpb.ListTasksResponse, error) {
	userID, err := uuid.Parse(req.UserId)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid user_id")
	}
	tasks, err := gs.ts.ListTasks(ctx, userID)
	if err != nil {
		return &taskpb.ListTasksResponse{Tasks: nil}, err
	}
	result := make([]*taskpb.Task, len(tasks))
	for i, task := range tasks {
		result[i] = toProto(task)
	}
	return &taskpb.ListTasksResponse{Tasks: result}, nil
}

func (gs *GRPCServer) GetTask(ctx context.Context, req *taskpb.GetTaskRequest) (*taskpb.GetTaskResponse, error) {
	taskID, err := uuid.Parse(req.TaskId)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid task_id")
	}
	task, err := gs.ts.GetTask(ctx, taskID)
	if err != nil {
		// A task deleted with its file is a normal answer, not a server fault:
		// say so with the code the API layer turns into a 404.
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, status.Error(codes.NotFound, "task not found")
		}
		return nil, err
	}
	return &taskpb.GetTaskResponse{Task: toProto(task)}, nil
}

func (gs *GRPCServer) UpdateStatus(ctx context.Context, req *taskpb.UpdateStatusRequest) (*taskpb.UpdateStatusResponse, error) {
	taskID, err := uuid.Parse(req.TaskId)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid task_id")
	}
	switch req.Status {
	case model.StatusCompleted, model.StatusFailed, model.StatusProcessing:
	default:
		return nil, status.Error(codes.InvalidArgument, "invalid status")
	}
	switch req.Stage {
	case "transcode", "transcribe-short", "transcribe-long", "merge":
	default:
		return nil, status.Error(codes.InvalidArgument, "invalid stage")
	}
	err = gs.ts.ReportStage(ctx, taskID, req.Stage, req.Status)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil, status.Error(codes.NotFound, "task or segment not found")
	case errors.Is(err, service.ErrSegmentResultEmpty),
		errors.Is(err, service.ErrMergeResultEmpty),
		errors.Is(err, meta.ErrMergeNotDispatched):
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	case err != nil:
		return nil, err
	}
	return &taskpb.UpdateStatusResponse{}, nil
}

func (gs *GRPCServer) DeleteTasksByInput(ctx context.Context, req *taskpb.DeleteTasksByInputRequest) (*taskpb.DeleteTasksByInputResponse, error) {
	userID, err := uuid.Parse(req.UserId)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid user_id")
	}
	fileID, err := uuid.Parse(req.InputFileId)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid input_file_id")
	}
	if err := gs.ts.DeleteByInput(ctx, userID, fileID); err != nil {
		if errors.Is(err, service.ErrTaskActive) {
			return nil, status.Error(codes.FailedPrecondition, "a task for this file is still running")
		}
		return nil, status.Error(codes.Internal, "delete tasks failed")
	}
	return &taskpb.DeleteTasksByInputResponse{}, nil
}

func toProto(t model.Task) *taskpb.Task {
	pt := &taskpb.Task{
		TaskId:       t.TaskID.String(),
		Type:         t.Type,
		UserId:       t.UserID.String(),
		InputFileId:  t.InputFileID.String(),
		OutputFileId: t.OutputFileID.String(),
		Status:       t.Status,
		Stage:        t.Stage,
		CreatedAt:    timestamppb.New(t.CreatedAt),
	}
	if t.FinishedAt != nil {
		pt.FinishedAt = timestamppb.New(*t.FinishedAt)
	}
	return pt
}
