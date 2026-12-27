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

// PrepareSegments 向 03 申请每个切片的上传地址。
func (r *GRPCReporter) PrepareSegments(ctx context.Context, jobID uuid.UUID, parts []normalizer.Segment) ([]string, error) {
	req := &taskpb.PrepareSegmentsRequest{
		TaskId:   jobID.String(),
		Segments: make([]*taskpb.SegmentRange, len(parts)),
	}
	for i, part := range parts {
		req.Segments[i] = &taskpb.SegmentRange{
			Index:   int32(i),
			StartMs: part.Start.Milliseconds(),
			EndMs:   part.End.Milliseconds(),
		}
	}
	resp, err := r.c.PrepareSegments(ctx, req)
	if err != nil {
		return nil, err
	}
	return orderedUploadURLs(resp.GetSegments(), len(parts))
}

// 03 返回的顺序可能与本地文件不同。先核对整批地址，再按切片编号上传。
func orderedUploadURLs(targets []*taskpb.SegmentUpload, count int) ([]string, error) {
	if len(targets) != count {
		return nil, fmt.Errorf("got %d upload targets for %d segments", len(targets), count)
	}
	urls := make([]string, count)
	seenFiles := make(map[string]bool, count)
	for _, target := range targets {
		i := int(target.GetIndex())
		if i < 0 || i >= count || urls[i] != "" {
			return nil, fmt.Errorf("invalid or duplicate segment index %d", i)
		}
		u, err := url.Parse(target.GetUploadUrl())
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return nil, fmt.Errorf("invalid upload target for segment %d", i)
		}
		if target.FileId == "" || seenFiles[target.FileId] {
			return nil, fmt.Errorf("invalid upload target for segment %d", i)
		}
		seenFiles[target.FileId] = true
		urls[i] = target.UploadUrl
	}
	return urls, nil
}

func (r *GRPCReporter) CompleteSegments(ctx context.Context, jobID uuid.UUID) error {
	_, err := r.c.CompleteSegments(ctx, &taskpb.CompleteSegmentsRequest{TaskId: jobID.String()})
	return err
}
