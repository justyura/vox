package client

import (
	"context"

	"github.com/google/uuid"
	filepb "github.com/justyura/vox/02_fileService/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type GRPCClient struct {
	c filepb.FileManagerClient
}

func NewGRPCClient(c filepb.FileManagerClient) *GRPCClient {
	return &GRPCClient{c: c}
}

func (g *GRPCClient) Download(ctx context.Context, userID, fileID uuid.UUID) (string, error) {
	reply, err := g.c.Download(ctx, &filepb.DownloadRequest{FileId: fileID.String(), UserId: userID.String()})
	if err != nil {
		return "", err
	}
	return reply.DownloadUrl, nil
}

func (g *GRPCClient) Request(ctx context.Context, userID, inputFileID uuid.UUID, resultFileName string) (string, string, uuid.UUID, error) {
	dl, err := g.Download(ctx, userID, inputFileID)
	if err != nil {
		return "", "", uuid.Nil, err
	}
	ul, err := g.c.Upload(ctx, &filepb.UploadRequest{UserId: userID.String(), Filename: resultFileName})
	if err != nil {
		return "", "", uuid.Nil, err
	}
	resultFileID, err := uuid.Parse(ul.FileId)
	if err != nil {
		return "", "", uuid.Nil, err
	}

	return dl, ul.UploadUrl, resultFileID, nil
}

func (g *GRPCClient) SegmentUpload(ctx context.Context, userID, fileID uuid.UUID, name string) (string, error) {
	reply, err := g.c.Upload(ctx, &filepb.UploadRequest{UserId: userID.String(), Filename: name, SegmentFileId: fileID.String()})
	if err != nil {
		return "", err
	}
	if reply.GetFileId() != fileID.String() || reply.GetUploadUrl() == "" {
		return "", status.Error(codes.FailedPrecondition, "invalid segment upload response")
	}
	return reply.UploadUrl, nil
}

func (g *GRPCClient) Complete(ctx context.Context, userID, fileID uuid.UUID) (int64, error) {
	reply, err := g.c.CompleteUpload(ctx, &filepb.CompleteUploadRequest{
		FileId: fileID.String(),
		UserId: userID.String(),
	})
	if err != nil {
		return 0, err
	}
	return reply.Size, nil
}

func (g *GRPCClient) Delete(ctx context.Context, userID, fileID uuid.UUID) error {
	_, err := g.c.DeleteFile(ctx, &filepb.DeleteFileRequest{
		UserId: userID.String(),
		FileId: fileID.String(),
	})
	// Already gone counts as deleted, so a delete that stopped halfway can be retried.
	if status.Code(err) == codes.NotFound {
		return nil
	}
	return err
}
