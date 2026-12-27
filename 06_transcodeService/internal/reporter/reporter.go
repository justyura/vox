package reporter

import (
	"context"

	"github.com/google/uuid"
	taskpb "github.com/justyura/vox/03_taskService/proto"
)

type GRPCReporter struct {
	c     taskpb.TaskManagerClient
	stage string
}

func New(c taskpb.TaskManagerClient, stage string) *GRPCReporter {
	return &GRPCReporter{
		c:     c,
		stage: stage,
	}
}

func (r *GRPCReporter) Report(ctx context.Context, jobID uuid.UUID, status string) error {
	_, err := r.c.UpdateStatus(ctx, &taskpb.UpdateStatusRequest{
		TaskId: jobID.String(),
		Status: status,
		Stage:  r.stage,
	})
	return err
}
