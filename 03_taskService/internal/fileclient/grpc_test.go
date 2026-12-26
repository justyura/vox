package client

import (
	"context"
	"testing"

	"github.com/google/uuid"
	filepb "github.com/justyura/vox/02_fileService/proto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Feature: 03 通过 gRPC 叫 02 删文件

// Scenario: 上次删到一半断了，再删一次时文件已经不在，当作删成功，后面的才能接着删
func TestDelete_AlreadyGone(t *testing.T) {
	// Given: 02 说文件不存在
	files := NewGRPCClient(&fakeFileManager{deleteErr: status.Error(codes.NotFound, "file not found")})

	// When: 删这个文件
	err := files.Delete(context.Background(), uuid.New(), uuid.New())

	// Then: 不报错
	if err != nil {
		t.Errorf("Delete: 得到错误 %v, 想要成功", err)
	}
}

// Scenario: 02 真的出错了，要报错，不能当作删成功
func TestDelete_FileServiceDown(t *testing.T) {
	// Given: 02 连不上
	files := NewGRPCClient(&fakeFileManager{deleteErr: status.Error(codes.Unavailable, "file service down")})

	// When: 删一个文件
	err := files.Delete(context.Background(), uuid.New(), uuid.New())

	// Then: 返回 02 的错误
	if status.Code(err) != codes.Unavailable {
		t.Errorf("Delete: 得到错误 %v, 想要 Unavailable", err)
	}
}

// 工具函数

// fakeFileManager：假的 02 服务，删文件时返回 deleteErr
type fakeFileManager struct {
	filepb.FileManagerClient
	deleteErr error
}

func (f *fakeFileManager) DeleteFile(ctx context.Context, req *filepb.DeleteFileRequest, opts ...grpc.CallOption) (*filepb.DeleteFileReply, error) {
	return &filepb.DeleteFileReply{}, f.deleteErr
}
