package reporter

import (
	"context"
	"fmt"
	"net/url"

	"github.com/google/uuid"
	taskpb "github.com/justyura/vox/03_taskService/proto"
	"github.com/justyura/vox/06_transcodeService/internal/normalizer"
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

// PrepareSegments 按切片编号整理上传地址，在上传第一个文件前检查整批响应。
func (r *GRPCReporter) PrepareSegments(ctx context.Context, jobID uuid.UUID, parts []normalizer.Segment) ([]string, error) {
	req := &taskpb.PrepareSegmentsRequest{TaskId: jobID.String()}
	for i, part := range parts {
		req.Segments = append(req.Segments, &taskpb.SegmentRange{Index: int32(i), StartMs: part.Start.Milliseconds(), EndMs: part.End.Milliseconds()})
	}
	resp, err := r.c.PrepareSegments(ctx, req)
	if err != nil {
		return nil, err
	}
	if len(resp.GetSegments()) != len(parts) {
		return nil, fmt.Errorf("got %d upload targets for %d segments", len(resp.GetSegments()), len(parts))
	}
	urls := make([]string, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, target := range resp.Segments {
		i := int(target.GetIndex())
		if i < 0 || i >= len(parts) || urls[i] != "" {
			return nil, fmt.Errorf("invalid or duplicate segment index %d", i)
		}
		u, err := url.Parse(target.GetUploadUrl())
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || target.FileId == "" || seen[target.FileId] {
			return nil, fmt.Errorf("invalid upload target for segment %d", i)
		}
		seen[target.FileId] = true
		urls[i] = target.UploadUrl
	}
	return urls, nil
}

func (r *GRPCReporter) CompleteSegments(ctx context.Context, jobID uuid.UUID) error {
	_, err := r.c.CompleteSegments(ctx, &taskpb.CompleteSegmentsRequest{TaskId: jobID.String()})
	return err
}
