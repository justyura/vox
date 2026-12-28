package service

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/justyura/vox/03_taskService/internal/model"
)

// DispatchSegments publishes confirmed segments in order, resuming at the first pending segment.
func (t *TaskServer) DispatchSegments(ctx context.Context, taskID uuid.UUID) error {
	for {
		sent, err := t.st.DispatchNextSegment(ctx, taskID, func(job model.SegmentJob) error {
			return t.sendSegment(ctx, job)
		})
		if err != nil || !sent {
			return err
		}
	}
}

func (t *TaskServer) sendSegment(ctx context.Context, job model.SegmentJob) error {
	inputURL, err := t.fc.Download(ctx, job.UserID, job.InputFileID)
	if err != nil {
		return fmt.Errorf("download URL for segment %s: %w", job.SegmentID, err)
	}
	name := "result-" + job.SegmentID.String() + ".json"
	outputURL, err := t.fc.SegmentUpload(ctx, job.UserID, job.ResultFileID, name)
	if err != nil {
		return fmt.Errorf("result upload URL for segment %s: %w", job.SegmentID, err)
	}
	if err := t.ds.Distribute(ctx, job.SegmentID, inputURL, outputURL, "transcribe-long", job.Language); err != nil {
		return fmt.Errorf("dispatch segment %s: %w", job.SegmentID, err)
	}
	return nil
}
