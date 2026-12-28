package client

import (
	"context"

	"github.com/google/uuid"
)

type FileClient interface {
	Download(ctx context.Context, userID, fileID uuid.UUID) (string, error)
	SegmentUpload(ctx context.Context, userID, fileID uuid.UUID, name string) (string, error)
	Request(ctx context.Context, userID, inputFileID uuid.UUID, resultFileName string) (inputURL, outputURL string, resultFileID uuid.UUID, err error)
	Complete(ctx context.Context, userID, fileID uuid.UUID) (int64, error)
	Delete(ctx context.Context, userID, fileID uuid.UUID) error
}
