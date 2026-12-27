package service

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/justyura/vox/03_taskService/internal/model"
)

var ErrInvalidSegments = errors.New("invalid segment ranges")

func (t *TaskServer) PrepareSegments(ctx context.Context, taskID uuid.UUID, segments []model.Segment) ([]model.SegmentUpload, error) {
	if len(segments) == 0 || segments[0].StartMS != 0 {
		return nil, ErrInvalidSegments
	}
	for i, part := range segments {
		if part.Index != i || part.EndMS <= part.StartMS {
			return nil, ErrInvalidSegments
		}
		// 相邻切片可重叠，但不能漏掉中间的音频。
		if i > 0 {
			prev := segments[i-1]
			if part.StartMS < prev.StartMS || part.StartMS > prev.EndMS || part.EndMS < prev.EndMS {
				return nil, ErrInvalidSegments
			}
		}
	}
	owner, uploads, err := t.st.PrepareSegments(ctx, taskID, segments)
	if err != nil {
		return nil, err
	}
	for i, part := range uploads {
		name := "segment-" + part.SegmentID.String() + ".wav"
		link, err := t.fc.SegmentUpload(ctx, owner, part.FileID, name)
		if err != nil {
			return nil, err
		}
		uploads[i].UploadURL = link
	}
	return uploads, nil
}

var ErrSegmentsNotReady = errors.New("task has no prepared segments or is not ready for confirmation")

func (t *TaskServer) CompleteSegments(ctx context.Context, taskID uuid.UUID) error {
	task, err := t.st.Get(ctx, taskID)
	if err != nil {
		return err
	}
	files, err := t.st.SegmentFileIDs(ctx, taskID)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return ErrSegmentsNotReady
	}
	// 首次确认已成功，但 06 没收到响应。不要再向 02 确认或重置父任务状态。
	if task.Stage == "transcribe-long" {
		return nil
	}
	if task.Stage != "transcode" || task.Status != model.StatusProcessing {
		return ErrSegmentsNotReady
	}

	for _, fileID := range files {
		size, err := t.fc.Complete(ctx, task.UserID, fileID)
		if err != nil {
			return err
		}
		if size <= 0 {
			return ErrSegmentsNotReady
		}
	}
	advanced, err := t.st.FinishSegmentUploads(ctx, taskID, files, time.Now())
	if err != nil || advanced {
		return err
	}
	// 并发请求可能已完成同一次阶段切换。
	current, err := t.st.Get(ctx, taskID)
	if err != nil {
		return err
	}
	if current.Stage != "transcribe-long" {
		return ErrSegmentsNotReady
	}
	return nil
}
