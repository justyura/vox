package grpcserver

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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
	userid, err := uuid.Parse(req.UserId)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid user_id")
	}
	fileid, err := uuid.Parse(req.InputFileId)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid input_file_id")
	}
	tasktype := req.Type
	// No worker handles other types: RabbitMQ would drop the message and the task would never end.
	if tasktype != "transcribe" {
		return nil, status.Error(codes.InvalidArgument, "unsupported task type")
	}

	taskid, err := gs.ts.CreateTask(ctx, userid, fileid, tasktype, req.Language)
	if err != nil {
		return nil, err
	}
	return &taskpb.CreateTaskResponse{TaskId: taskid.String()}, nil
}

func (gs *GRPCServer) ListTasks(ctx context.Context, req *taskpb.ListTasksRequest) (*taskpb.ListTasksResponse, error) {
	userid, err := uuid.Parse(req.UserId)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid user_id")
	}
	tasks, err := gs.ts.ListTasks(ctx, userid)
	if err != nil {
		return &taskpb.ListTasksResponse{Tasks: nil}, err
	}
	pts := make([]*taskpb.Task, 0, len(tasks))
	for _, t := range tasks {
		pts = append(pts, toproto(t))
	}
	return &taskpb.ListTasksResponse{Tasks: pts}, nil
}

func (gs *GRPCServer) GetTask(ctx context.Context, req *taskpb.GetTaskRequest) (*taskpb.GetTaskResponse, error) {
	taskid, err := uuid.Parse(req.TaskId)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid task_id")
	}
	task, err := gs.ts.GetTask(ctx, taskid)
	if err != nil {
		// A task deleted with its file is a normal answer, not a server fault:
		// say so with the code the API layer turns into a 404.
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, status.Error(codes.NotFound, "task not found")
		}
		return nil, err
	}
	return &taskpb.GetTaskResponse{Task: toproto(task)}, nil
}

func (gs *GRPCServer) UpdateStatus(ctx context.Context, req *taskpb.UpdateStatusRequest) (*taskpb.UpdateStatusResponse, error) {
	taskid, err := uuid.Parse(req.TaskId)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid task_id")
	}
	s := req.Status
	if s != model.StatusCompleted && s != model.StatusFailed && s != model.StatusProcessing {
		return nil, status.Error(codes.InvalidArgument, "invalid status")
	}
	stage := req.GetStage()
	switch stage {
	case "transcode", "transcribe-short", "transcribe-long":
	default:
		return nil, status.Error(codes.InvalidArgument, "invalid stage")
	}
	if err := gs.ts.ReportStage(ctx, taskid, stage, s); err != nil {
		return nil, err
	}
	return &taskpb.UpdateStatusResponse{}, nil
}

func (gs *GRPCServer) DeleteTasksByInput(ctx context.Context, req *taskpb.DeleteTasksByInputRequest) (*taskpb.DeleteTasksByInputResponse, error) {
	userid, err := uuid.Parse(req.UserId)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid user_id")
	}
	fileid, err := uuid.Parse(req.InputFileId)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid input_file_id")
	}
	if err := gs.ts.DeleteByInput(ctx, userid, fileid); err != nil {
		if errors.Is(err, service.ErrTaskActive) {
			return nil, status.Error(codes.FailedPrecondition, "a task for this file is still running")
		}
		return nil, status.Error(codes.Internal, "delete tasks failed")
	}
	return &taskpb.DeleteTasksByInputResponse{}, nil
}

func toproto(t model.Task) *taskpb.Task {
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
