package service

import (
	"context"
	"errors"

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
