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
)

func (gs *GRPCServer) PrepareSegments(ctx context.Context, req *taskpb.PrepareSegmentsRequest) (*taskpb.PrepareSegmentsResponse, error) {
	id, err := uuid.Parse(req.GetTaskId())
	if err != nil || id == uuid.Nil {
		return nil, status.Error(codes.InvalidArgument, "invalid task_id")
	}
	parts := make([]model.Segment, len(req.Segments))
	for i, s := range req.Segments {
		parts[i] = model.Segment{
			Index:   int(s.GetIndex()),
			StartMS: s.GetStartMs(),
			EndMS:   s.GetEndMs(),
		}
	}
	uploads, err := gs.ts.PrepareSegments(ctx, id, parts)
	switch {
	case errors.Is(err, service.ErrInvalidSegments):
		return nil, status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, pgx.ErrNoRows):
		return nil, status.Error(codes.NotFound, "task not found")
	case errors.Is(err, meta.ErrSegmentConflict):
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	case err != nil:
		return nil, err
	}
	resp := &taskpb.PrepareSegmentsResponse{}
	for _, u := range uploads {
		resp.Segments = append(resp.Segments, &taskpb.SegmentUpload{
			Index:     int32(u.Index),
			SegmentId: u.SegmentID.String(),
			FileId:    u.FileID.String(),
			UploadUrl: u.UploadURL,
		})
	}
	return resp, nil
}

func (gs *GRPCServer) CompleteSegments(ctx context.Context, req *taskpb.CompleteSegmentsRequest) (*taskpb.CompleteSegmentsResponse, error) {
	id, err := uuid.Parse(req.GetTaskId())
	if err != nil || id == uuid.Nil {
		return nil, status.Error(codes.InvalidArgument, "invalid task_id")
	}
	err = gs.ts.CompleteSegments(ctx, id)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil, status.Error(codes.NotFound, "task not found")
	case errors.Is(err, service.ErrSegmentsNotReady):
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	case err != nil:
		return nil, err
	}
	return &taskpb.CompleteSegmentsResponse{}, nil
}
