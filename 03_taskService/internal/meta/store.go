package meta

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/justyura/vox/03_taskService/internal/model"
)

type Store interface {
	DispatchNextSegment(ctx context.Context, taskID uuid.UUID, send func(model.SegmentJob) error) (bool, error)
	DispatchMerge(ctx context.Context, taskID uuid.UUID, send func(model.MergeJob) error) error
	GetSegmentState(ctx context.Context, segmentID uuid.UUID) (model.SegmentState, error)
	UpdateSegmentStatus(ctx context.Context, segmentID uuid.UUID, stage, status string) error
	SegmentFileIDs(ctx context.Context, taskID uuid.UUID) ([]uuid.UUID, error)
	FinishSegmentUploads(ctx context.Context, taskID uuid.UUID, files []uuid.UUID, at time.Time) (bool, error)
	PrepareSegments(ctx context.Context, taskID uuid.UUID, segments []model.Segment) (uuid.UUID, []model.SegmentUpload, error)
	Create(ctx context.Context, t *model.Task) error
	List(ctx context.Context, user uuid.UUID) ([]model.Task, error)
	Get(ctx context.Context, taskID uuid.UUID) (model.Task, error)
	UpdateStatus(ctx context.Context, taskID uuid.UUID, stage, status string, at time.Time) error
	Advance(ctx context.Context, taskID uuid.UUID, fromStage, toStage string, outputFileID uuid.UUID, completedAt, dispatchedAt time.Time) (bool, error)
	ListByInput(ctx context.Context, userID, inputFileID uuid.UUID) ([]model.Task, error)
	DeleteByInput(ctx context.Context, userID, inputFileID uuid.UUID) error
}
