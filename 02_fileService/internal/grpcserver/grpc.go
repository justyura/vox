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
	userid, err := uuid.Parse(req.UserId)
	if err != nil {
		return nil, err
	}
	if req.SegmentFileId != "" {
		id, err := uuid.Parse(req.SegmentFileId)
		if err != nil || id == uuid.Nil || userid == uuid.Nil || req.Filename == "" {
			return nil, status.Error(codes.InvalidArgument, "invalid segment upload")
		}
		link, err := gs.fs.PrepareSegmentUpload(ctx, userid, id, req.Filename)
		if errors.Is(err, model.ErrSegmentConflict) {
			return nil, status.Error(codes.FailedPrecondition, "segment file unavailable")
		}
		if err != nil {
			return nil, err
		}
		return &filepb.UploadReply{FileId: id.String(), UploadUrl: link}, nil
	}
	fileid, link, err := gs.fs.Upload(ctx, userid, req.Filename)
	if err != nil {
		return nil, err
	}
	return &filepb.UploadReply{
		FileId:    fileid,
		UploadUrl: link,
	}, nil
}

func (gs *GRPCServer) Download(ctx context.Context, req *filepb.DownloadRequest) (*filepb.DownloadReply, error) {
	fileid, err := uuid.Parse(req.FileId)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid file_id")
	}
	userid, err := uuid.Parse(req.UserId)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid user_id")
	}
	link, err := gs.fs.Download(ctx, userid, fileid)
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
	fileid, err := uuid.Parse(req.FileId)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid file_id")
	}
	userid, err := uuid.Parse(req.UserId)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid user_id")
	}
	size, err := gs.fs.CompleteUpload(ctx, userid, fileid)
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
	ownerid, err := uuid.Parse(req.UserId)
	if err != nil {
		return nil, err
	}
	files, err := gs.fs.Listfiles(ctx, ownerid)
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
	fileid, err := uuid.Parse(req.FileId)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid file_id")
	}
	userid, err := uuid.Parse(req.UserId)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid user_id")
	}
	if err := gs.fs.Delete(ctx, userid, fileid); err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return nil, status.Error(codes.NotFound, "file not found")
		}
		return nil, status.Error(codes.Internal, "delete file failed")
	}
	return &filepb.DeleteFileReply{}, nil
}
