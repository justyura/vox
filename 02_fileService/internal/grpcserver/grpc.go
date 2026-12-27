package grpcserver

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/justyura/vox/02_fileService/internal/model"
	"github.com/justyura/vox/02_fileService/internal/service"
	filepb "github.com/justyura/vox/02_fileService/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type GRPCServer struct {
	filepb.UnimplementedFileManagerServer
	fs *service.FileServer
}

func New(fs *service.FileServer) *GRPCServer {
	return &GRPCServer{
		fs: fs,
	}
}

func (gs *GRPCServer) Upload(ctx context.Context, req *filepb.UploadRequest) (*filepb.UploadReply, error) {
	userID, err := uuid.Parse(req.UserId)
	if err != nil {
		return nil, err
	}
	if req.SegmentFileId != "" {
		id, err := uuid.Parse(req.SegmentFileId)
		if err != nil || id == uuid.Nil || userID == uuid.Nil || req.Filename == "" {
			return nil, status.Error(codes.InvalidArgument, "invalid segment upload")
		}
		link, err := gs.fs.PrepareSegmentUpload(ctx, userID, id, req.Filename)
		if errors.Is(err, model.ErrSegmentConflict) {
			return nil, status.Error(codes.FailedPrecondition, "segment file unavailable")
		}
		if err != nil {
			return nil, err
		}
		return &filepb.UploadReply{FileId: id.String(), UploadUrl: link}, nil
	}
	fileID, link, err := gs.fs.Upload(ctx, userID, req.Filename)
	if err != nil {
		return nil, err
	}
	return &filepb.UploadReply{
		FileId:    fileID,
		UploadUrl: link,
	}, nil
}

func (gs *GRPCServer) Download(ctx context.Context, req *filepb.DownloadRequest) (*filepb.DownloadReply, error) {
	userID, fileID, err := parseFileIDs(req.UserId, req.FileId)
	if err != nil {
		return nil, err
	}
	link, err := gs.fs.Download(ctx, userID, fileID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return nil, status.Error(codes.NotFound, "file not found")
		}
		return nil, status.Error(codes.Internal, "download failed")
	}
	return &filepb.DownloadReply{
		DownloadUrl: link,
	}, nil
}

func (gs *GRPCServer) CompleteUpload(ctx context.Context, req *filepb.CompleteUploadRequest) (*filepb.CompleteUploadReply, error) {
	userID, fileID, err := parseFileIDs(req.UserId, req.FileId)
	if err != nil {
		return nil, err
	}
	size, err := gs.fs.CompleteUpload(ctx, userID, fileID)
	if err != nil {
		switch {
		case errors.Is(err, model.ErrNotFound):
			return nil, status.Error(codes.NotFound, "file not found")
		case errors.Is(err, service.ErrUploadIncomplete):
			return nil, status.Error(codes.FailedPrecondition, "upload not completed")
		default:
			return nil, status.Error(codes.Internal, "complete upload failed")
		}
	}
	return &filepb.CompleteUploadReply{Size: size}, nil
}

func (gs *GRPCServer) ListFiles(ctx context.Context, req *filepb.ListFilesRequest) (*filepb.ListFilesReply, error) {
	ownerID, err := uuid.Parse(req.UserId)
	if err != nil {
		return nil, err
	}
	files, err := gs.fs.ListFiles(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	reply := &filepb.ListFilesReply{}
	for _, f := range files {
		reply.Files = append(reply.Files, &filepb.FileInfo{
			FileId:    f.FileID.String(),
			Owner:     f.Owner.String(),
			FileName:  f.FileName,
			Size:      f.Size,
			Status:    f.Status,
			CreatedAt: f.CreatedAt.Format(time.RFC3339),
		})
	}
	return reply, nil
}

func (gs *GRPCServer) DeleteFile(ctx context.Context, req *filepb.DeleteFileRequest) (*filepb.DeleteFileReply, error) {
	userID, fileID, err := parseFileIDs(req.UserId, req.FileId)
	if err != nil {
		return nil, err
	}
	if err := gs.fs.Delete(ctx, userID, fileID); err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return nil, status.Error(codes.NotFound, "file not found")
		}
		return nil, status.Error(codes.Internal, "delete file failed")
	}
	return &filepb.DeleteFileReply{}, nil
}

func parseFileIDs(user, file string) (userID, fileID uuid.UUID, err error) {
	fileID, err = uuid.Parse(file)
	if err != nil {
		return uuid.Nil, uuid.Nil, status.Error(codes.InvalidArgument, "invalid file_id")
	}
	userID, err = uuid.Parse(user)
	if err != nil {
		return uuid.Nil, uuid.Nil, status.Error(codes.InvalidArgument, "invalid user_id")
	}
	return userID, fileID, nil
}
