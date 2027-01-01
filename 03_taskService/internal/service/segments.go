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
	if err := validateSegments(segments); err != nil {
		return nil, err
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

func validateSegments(segments []model.Segment) error {
	if len(segments) == 0 || segments[0].StartMS != 0 {
		return ErrInvalidSegments
	}
	for i, part := range segments {
		if part.Index != i || part.EndMS <= part.StartMS {
			return ErrInvalidSegments
		}
		if i == 0 {
			continue
		}
		// 允许相邻切片重叠，但时间不能倒退，也不能漏掉中间的音频。
		prev := segments[i-1]
		if part.StartMS < prev.StartMS || part.EndMS < prev.EndMS {
			return ErrInvalidSegments
		}
		if part.StartMS > prev.EndMS {
			return ErrInvalidSegments
		}
	}
	return nil
}

var ErrSegmentResultEmpty = errors.New("segment result file is empty")

func (t *TaskServer) reportSegment(ctx context.Context, segmentID uuid.UUID, stage, status string) error {
	part, err := t.st.GetSegmentState(ctx, segmentID)
	if err != nil {
		return err
	}
	if stage != part.ParentStage || part.ParentStatus == model.StatusCompleted || part.ParentStatus == model.StatusFailed {
		return nil
	}
	if part.Status != model.StatusDispatched && part.Status != model.StatusProcessing {
		return nil
	}

	// 只确认本片的转写结果。父任务要等所有切片合并后才能完成。
	if status == model.StatusCompleted {
		size, err := t.fc.Complete(ctx, part.UserID, part.ResultFileID)
		if err != nil {
			return err
		}
		if size <= 0 {
			return ErrSegmentResultEmpty
		}
	}
	return t.st.UpdateSegmentStatus(ctx, segmentID, stage, status)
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
	if task.Stage != "transcode" {
		return t.resumeSegmentDispatch(ctx, task)
	}
	if task.Status != model.StatusProcessing {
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
	if err != nil {
		return err
	}
	if advanced {
		// 先提交上传确认，再逐片派发。派发失败不回退到转码阶段。
		return t.DispatchSegments(ctx, taskID)
	}
	// 并发请求可能已完成同一次阶段切换。
	current, err := t.st.Get(ctx, taskID)
	if err != nil {
		return err
	}
	return t.resumeSegmentDispatch(ctx, current)
}

// 重复通知不再向 02 确认 WAV。只补发仍为 pending 的切片，已进入合并则忽略。
func (t *TaskServer) resumeSegmentDispatch(ctx context.Context, task model.Task) error {
	switch task.Stage {
	case "transcribe-long":
		if task.Status == model.StatusPending {
			return t.DispatchSegments(ctx, task.TaskID)
		}
		return nil
	case "merge":
		return nil
	default:
		return ErrSegmentsNotReady
	}
}
