package grpcserver

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/justyura/vox/02_fileService/internal/blob"
	"github.com/justyura/vox/02_fileService/internal/meta"
	"github.com/justyura/vox/02_fileService/internal/model"
	"github.com/justyura/vox/02_fileService/internal/service"
	filepb "github.com/justyura/vox/02_fileService/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// Feature: gRPC 错误码 — 02 把内部的错误翻译成错误码，01 靠它决定给用户返回 404、409 还是 500

// Scenario: 完成上传时出错，错误码要对得上
func TestCompleteUpload_ErrorCodes(t *testing.T) {
	user := uuid.New()
	fileID := uuid.NewString()

	cases := []struct {
		name     string
		fileID   string
		storeErr error // 数据库返回的错误
		ossErr   error // OSS 返回的错误
		want     codes.Code
	}{
		{"file_id 不是 uuid", "abc", nil, nil, codes.InvalidArgument},
		{"文件不存在", fileID, model.ErrNotFound, nil, codes.NotFound},
		{"还没传完", fileID, nil, model.ErrNotFound, codes.FailedPrecondition},
		{"OSS 出错", fileID, nil, errDown, codes.Internal},
	}
	for _, c := range cases {
		gs := newServer(user, c.storeErr, c.ossErr)

		_, err := gs.CompleteUpload(context.Background(), &filepb.CompleteUploadRequest{UserId: user.String(), FileId: c.fileID})

		if got := status.Code(err); got != c.want {
			t.Errorf("%s: 错误码 %s, 想要 %s", c.name, got, c.want)
		}
	}
}

// Scenario: 下载时出错，错误码要对得上
func TestDownload_ErrorCodes(t *testing.T) {
	user := uuid.New()
	fileID := uuid.NewString()

	cases := []struct {
		name     string
		fileID   string
		storeErr error // 数据库返回的错误
		ossErr   error // OSS 返回的错误
		want     codes.Code
	}{
		{"file_id 不是 uuid", "abc", nil, nil, codes.InvalidArgument},
		{"文件不存在", fileID, model.ErrNotFound, nil, codes.NotFound},
		{"OSS 出错", fileID, nil, errDown, codes.Internal},
	}
	for _, c := range cases {
		gs := newServer(user, c.storeErr, c.ossErr)

		_, err := gs.Download(context.Background(), &filepb.DownloadRequest{UserId: user.String(), FileId: c.fileID})

		if got := status.Code(err); got != c.want {
			t.Errorf("%s: 错误码 %s, 想要 %s", c.name, got, c.want)
		}
	}
}

// Scenario: 删除时出错，错误码要对得上
func TestDeleteFile_ErrorCodes(t *testing.T) {
	user := uuid.New()
	fileID := uuid.NewString()

	cases := []struct {
		name     string
		fileID   string
		storeErr error // 数据库返回的错误
		ossErr   error // OSS 返回的错误
		want     codes.Code
	}{
		{"file_id 不是 uuid", "abc", nil, nil, codes.InvalidArgument},
		{"文件不存在", fileID, model.ErrNotFound, nil, codes.NotFound},
		{"OSS 出错", fileID, nil, errDown, codes.Internal},
	}
	for _, c := range cases {
		gs := newServer(user, c.storeErr, c.ossErr)

		_, err := gs.DeleteFile(context.Background(), &filepb.DeleteFileRequest{UserId: user.String(), FileId: c.fileID})

		if got := status.Code(err); got != c.want {
			t.Errorf("%s: 错误码 %s, 想要 %s", c.name, got, c.want)
		}
	}
}

// Feature: 文件列表 — 把数据库里的文件原样交给 01

// Scenario: 列表里有一个文件，6 个字段都要带出去，时间是 RFC3339 格式
func TestListFiles(t *testing.T) {
	// Given: 用户有一个文件，每个字段都有值
	user := uuid.New()
	fileID := uuid.New()
	store := &fakeStore{list: []model.File{{
		FileID:    fileID,
		Owner:     user,
		FileName:  "talk.mp3",
		Size:      1234,
		Status:    "ready",
		CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}}}
	gs := New(service.NewFileServer(&fakeOSS{}, store))

	// When: 查这个用户的文件列表
	reply, err := gs.ListFiles(context.Background(), &filepb.ListFilesRequest{UserId: user.String()})
	if err != nil {
		t.Fatalf("ListFiles 出错: %v", err)
	}

	// Then: 只有这一个文件，字段都对得上
	want := &filepb.ListFilesReply{Files: []*filepb.FileInfo{{
		FileId:    fileID.String(),
		Owner:     user.String(),
		FileName:  "talk.mp3",
		Size:      1234,
		Status:    "ready",
		CreatedAt: "2026-01-02T03:04:05Z",
	}}}
	if !proto.Equal(reply, want) {
		t.Errorf("\n得到 %v\n想要 %v", reply, want)
	}
}

// 工具函数

var errDown = errors.New("down")

// newServer 创建一个 02 服务，数据库和 OSS 按设定出错，nil 表示正常
func newServer(user uuid.UUID, storeErr, ossErr error) *GRPCServer {
	store := &fakeStore{owner: user, err: storeErr}
	oss := &fakeOSS{err: ossErr}
	return New(service.NewFileServer(oss, store))
}

// fakeStore：查什么文件都有，都属于 owner；list 是文件列表；err 不为空时查询出错。
// 嵌入 interface，没用到的方法不用写。
type fakeStore struct {
	meta.Store
	owner uuid.UUID
	list  []model.File
	err   error
}

func (s *fakeStore) Get(ctx context.Context, fileID uuid.UUID) (model.File, error) {
	if s.err != nil {
		return model.File{}, s.err
	}
	return model.File{FileID: fileID, Owner: s.owner}, nil
}

func (s *fakeStore) List(ctx context.Context, owner uuid.UUID) ([]model.File, error) {
	return s.list, s.err
}

// fakeOSS：每个操作都返回设定好的 err
type fakeOSS struct {
	blob.OSS
	err error
}

func (o *fakeOSS) Stat(ctx context.Context, fileID string) (int64, error) {
	return 0, o.err
}

func (o *fakeOSS) Download(ctx context.Context, fileID string) (string, error) {
	return "", o.err
}

func (o *fakeOSS) Delete(ctx context.Context, fileID string) error {
	return o.err
}
