package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/justyura/vox/03_taskService/internal/model"
)

// 合并时 job_id 换回父任务 ID，输入是每片 JSON 的下载地址和原录音时间范围。
type mergeMessage struct {
	JobID     uuid.UUID      `json:"job_id"`
	Segments  []mergeSegment `json:"segments"`
	OutputURL string         `json:"output_url"`
}

type mergeSegment struct {
	model.Segment
	ResultURL string `json:"result_url"`
}

func (t *TaskServer) DispatchMerge(ctx context.Context, taskID uuid.UUID) error {
	return t.st.DispatchMerge(ctx, taskID, func(job model.MergeJob) error {
		return t.sendMerge(ctx, job)
	})
}

func (t *TaskServer) sendMerge(ctx context.Context, job model.MergeJob) error {
	msg := mergeMessage{JobID: job.TaskID, Segments: make([]mergeSegment, len(job.Segments))}
	for i, part := range job.Segments {
		link, err := t.fc.Download(ctx, job.UserID, part.ResultFileID)
		if err != nil {
			return fmt.Errorf("download URL for segment result %d: %w", part.Index, err)
		}
		if link == "" {
			return fmt.Errorf("empty download URL for segment result %d", part.Index)
		}
		msg.Segments[i] = mergeSegment{Segment: part.Segment, ResultURL: link}
	}

	// 切片路径没有上传整段 WAV，复用 CreateTask 预留的文件 ID，刷新上传地址即可。
	outputURL, err := t.fc.SegmentUpload(ctx, job.UserID, job.OutputFileID, taskOutputName(job.TaskID))
	if err != nil {
		return fmt.Errorf("merge upload URL: %w", err)
	}
	msg.OutputURL = outputURL
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return t.ds.Publish(ctx, "merge", body)
}

var ErrMergeResultEmpty = errors.New("merged transcript is empty")

func (t *TaskServer) confirmMergeResult(ctx context.Context, userID, outputFileID uuid.UUID) error {
	size, err := t.fc.Complete(ctx, userID, outputFileID)
	if err != nil {
		return err
	}
	if size <= 0 {
		return ErrMergeResultEmpty
	}
	return nil
}
