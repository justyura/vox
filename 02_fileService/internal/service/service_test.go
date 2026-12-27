package service

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/justyura/vox/02_fileService/internal/model"
)

// Feature: 文件 — 记录文件、发预签名地址，用户只能动自己的文件

// Scenario: 申请上传 talk.mp3 → 前端传到 OSS → 完成 → 列表里有它 → 拿到下载链接 → 删除
func TestFileServer(t *testing.T) {
	// Given: 用户 u1；数据库和 OSS 是假的，都是空的
	store := newFakeStore()
	oss := newFakeOSS()
	fs := NewFileServer(oss, store)
	ctx := context.Background()
	u1 := uuid.New()

	// When: u1 申请上传 talk.mp3
	// Then: 有 fileID 和上传链接；数据库多了一条 u1 的记录，状态 pending
	idStr, link, err := fs.Upload(ctx, u1, "talk.mp3")
	if err != nil {
		t.Fatalf("Upload 出错: %v", err)
	}
	if link == "" {
		t.Errorf("Upload: 上传链接是空的")
	}
	fileID, err := uuid.Parse(idStr)
	if err != nil {
		t.Fatalf("Upload: fileID %q 不是 uuid", idStr)
	}
	rec := store.files[fileID]
	if rec.Owner != u1 || rec.FileName != "talk.mp3" || rec.Status != "pending" {
		t.Errorf("Upload: 记录是 %+v, 想要 u1 的 talk.mp3，状态 pending", rec)
	}

	// Given: 前端已经把 1234 字节直接传到了 OSS（不经过 02，这里直接放进假 OSS）
	oss.objects[idStr] = 1234

	// When: u1 告诉服务器传完了
	// Then: 返回 1234；记录变成 ready、大小 1234
	size, err := fs.CompleteUpload(ctx, u1, fileID)
	if err != nil {
		t.Fatalf("CompleteUpload 出错: %v", err)
	}
	if size != 1234 {
		t.Errorf("CompleteUpload: 得到 %d, 想要 1234", size)
	}
	rec = store.files[fileID]
	if rec.Status != "ready" || rec.Size != 1234 {
		t.Errorf("CompleteUpload: 记录是 %+v, 想要 ready、1234", rec)
	}

	// When: u1 看文件列表
	// Then: 只有这一个文件
	list, err := fs.Listfiles(ctx, u1)
	if err != nil {
		t.Fatalf("Listfiles 出错: %v", err)
	}
	if len(list) != 1 || list[0].FileID != fileID {
		t.Errorf("Listfiles: 得到 %+v, 想要只有 %s", list, fileID)
	}

	// When: u1 下载
	// Then: 有下载链接
	dl, err := fs.Download(ctx, u1, fileID)
	if err != nil {
		t.Fatalf("Download 出错: %v", err)
	}
	if dl == "" {
		t.Errorf("Download: 下载链接是空的")
	}

	// When: u1 删除
	// Then: OSS 里的对象和数据库记录都没了
	if err := fs.Delete(ctx, u1, fileID); err != nil {
		t.Fatalf("Delete 出错: %v", err)
	}
	if _, ok := oss.objects[idStr]; ok {
		t.Errorf("Delete: OSS 里还有这个对象")
	}
	if _, ok := store.files[fileID]; ok {
		t.Errorf("Delete: 数据库里还有这条记录")
	}
}

// Scenario: u2 想下载、删除 u1 的文件，都得到"不存在"，文件不受影响
func TestOtherUser(t *testing.T) {
	// Given: u1 有一个已经传好的文件
	store := newFakeStore()
	oss := newFakeOSS()
	fs := NewFileServer(oss, store)
	ctx := context.Background()
	u1 := uuid.New()
	u2 := uuid.New()
	fileID := uuid.New()
	store.files[fileID] = model.File{FileID: fileID, Owner: u1, FileName: "talk.mp3", Status: "ready"}
	oss.objects[fileID.String()] = 1234

	// When: u2 下载 u1 的文件
	// Then: 不存在，也没有下载链接
	link, err := fs.Download(ctx, u2, fileID)
	if !errors.Is(err, model.ErrNotFound) {
		t.Errorf("Download: 得到错误 %v, 想要 ErrNotFound", err)
	}
	if link != "" {
		t.Errorf("Download: 给了 u2 下载链接 %s", link)
	}

	// When: u2 删除 u1 的文件
	// Then: 不存在；OSS 里的对象和数据库记录都还在
	err = fs.Delete(ctx, u2, fileID)
	if !errors.Is(err, model.ErrNotFound) {
		t.Errorf("Delete: 得到错误 %v, 想要 ErrNotFound", err)
	}
	if _, ok := oss.objects[fileID.String()]; !ok {
		t.Errorf("Delete: u2 删掉了 u1 在 OSS 里的对象")
	}
	if _, ok := store.files[fileID]; !ok {
		t.Errorf("Delete: u2 删掉了 u1 的数据库记录")
	}
}

// Scenario: u2 不能把 u1 的文件标记成上传完成
func TestCompleteUpload_OtherUser(t *testing.T) {
	// Given: u1 的文件已经传到 OSS，但还没有确认，状态是 pending
	store := newFakeStore()
	oss := newFakeOSS()
	fs := NewFileServer(oss, store)
	ctx := context.Background()
	u1 := uuid.New()
	u2 := uuid.New()
	fileID := uuid.New()
	store.files[fileID] = model.File{FileID: fileID, Owner: u1, FileName: "talk.mp3", Status: "pending"}
	oss.objects[fileID.String()] = 1234

	// When: u2 告诉服务器这个文件传完了
	_, err := fs.CompleteUpload(ctx, u2, fileID)

	// Then: 不存在；状态还是 pending
	if !errors.Is(err, model.ErrNotFound) {
		t.Errorf("CompleteUpload: 得到错误 %v, 想要 ErrNotFound", err)
	}
	if got := store.files[fileID].Status; got != "pending" {
		t.Errorf("CompleteUpload: 状态是 %s, 想要 pending", got)
	}
}

// Scenario: 前端说传完了，但 OSS 里没有这个文件，返回"没传完"，状态还是 pending
func TestCompleteUpload_NotUploaded(t *testing.T) {
	// Given: u1 申请了上传，但文件没有真的传到 OSS
	store := newFakeStore()
	oss := newFakeOSS()
	fs := NewFileServer(oss, store)
	ctx := context.Background()
	u1 := uuid.New()
	idStr, _, err := fs.Upload(ctx, u1, "talk.mp3")
	if err != nil {
		t.Fatalf("Upload 出错: %v", err)
	}
	fileID := uuid.MustParse(idStr)

	// When: u1 告诉服务器传完了
	_, err = fs.CompleteUpload(ctx, u1, fileID)

	// Then: 没传完；记录的状态还是 pending
	if !errors.Is(err, ErrUploadIncomplete) {
		t.Errorf("CompleteUpload: 得到错误 %v, 想要 ErrUploadIncomplete", err)
	}
	if got := store.files[fileID].Status; got != "pending" {
		t.Errorf("CompleteUpload: 状态是 %s, 想要 pending", got)
	}
}

// Scenario: 删除时 OSS 出错，数据库记录要保留，等 OSS 恢复后可以再删一次
func TestDelete_OSSError(t *testing.T) {
	// Given: u1 有一个已经传好的文件，但 OSS 现在删不了东西
	store := newFakeStore()
	oss := newFakeOSS()
	fs := NewFileServer(oss, store)
	ctx := context.Background()
	u1 := uuid.New()
	fileID := uuid.New()
	store.files[fileID] = model.File{FileID: fileID, Owner: u1, FileName: "talk.mp3", Status: "ready"}
	oss.objects[fileID.String()] = 1234
	oss.deleteErr = errors.New("oss down")

	// When: u1 删除文件
	// Then: 报错；数据库记录还在
	if err := fs.Delete(ctx, u1, fileID); !errors.Is(err, oss.deleteErr) {
		t.Errorf("Delete: 得到错误 %v, 想要 oss down", err)
	}
	if _, ok := store.files[fileID]; !ok {
		t.Fatalf("Delete: OSS 没删掉，数据库记录却没了")
	}

	// When: OSS 恢复了，u1 再删一次
	// Then: 成功；对象和记录都没了
	oss.deleteErr = nil
	if err := fs.Delete(ctx, u1, fileID); err != nil {
		t.Fatalf("再删一次出错: %v", err)
	}
	if len(oss.objects) != 0 || len(store.files) != 0 {
		t.Errorf("再删一次: 还剩 %d 个对象、%d 条记录, 想要都是 0", len(oss.objects), len(store.files))
	}
}

// 工具函数

// fakeStore：用 map 代替 postgres
type fakeStore struct {
	files map[uuid.UUID]model.File
}

func newFakeStore() *fakeStore {
	return &fakeStore{files: map[uuid.UUID]model.File{}}
}

// 和 postgres 版本一样：新记录的状态是 pending
func (s *fakeStore) Create(ctx context.Context, f *model.File) error {
	f.Status = "pending"
	s.files[f.FileID] = *f
	return nil
}

func (s *fakeStore) ReserveSegment(ctx context.Context, f *model.File) error {
	if old, ok := s.files[f.FileID]; ok {
		if old.Owner != f.Owner || old.FileName != f.FileName || old.Status != "pending" {
			return model.ErrSegmentConflict
		}
		return nil
	}
	return s.Create(ctx, f)
}

func (s *fakeStore) List(ctx context.Context, owner uuid.UUID) ([]model.File, error) {
	var out []model.File
	for _, f := range s.files {
		if f.Owner == owner {
			out = append(out, f)
		}
	}
	return out, nil
}

// 和 postgres 版本一样：状态改成 ready，记下大小
func (s *fakeStore) MarkReady(ctx context.Context, fileID string, size int64) error {
	id, err := uuid.Parse(fileID)
	if err != nil {
		return err
	}
	f := s.files[id]
	f.Status = "ready"
	f.Size = size
	s.files[id] = f
	return nil
}

func (s *fakeStore) Get(ctx context.Context, fileID uuid.UUID) (model.File, error) {
	f, ok := s.files[fileID]
	if !ok {
		return model.File{}, model.ErrNotFound
	}
	return f, nil
}

func (s *fakeStore) Delete(ctx context.Context, fileID uuid.UUID) error {
	delete(s.files, fileID)
	return nil
}

// fakeOSS：用 map 代替对象存储，key 是 fileID，value 是大小。deleteErr 不为空时，删除会失败
type fakeOSS struct {
	objects   map[string]int64
	deleteErr error
}

func newFakeOSS() *fakeOSS {
	return &fakeOSS{objects: map[string]int64{}}
}

func (o *fakeOSS) Upload(ctx context.Context, fileID string) (string, error) {
	return "https://oss.example/upload/" + fileID, nil
}

func (o *fakeOSS) Download(ctx context.Context, fileID string) (string, error) {
	return "https://oss.example/download/" + fileID, nil
}

// 对象不存在时返回 ErrNotFound，和真实实现一样
func (o *fakeOSS) Stat(ctx context.Context, fileID string) (int64, error) {
	size, ok := o.objects[fileID]
	if !ok {
		return 0, model.ErrNotFound
	}
	return size, nil
}

func (o *fakeOSS) Delete(ctx context.Context, fileID string) error {
	if o.deleteErr != nil {
		return o.deleteErr
	}
	delete(o.objects, fileID)
	return nil
}

func TestPrepareSegmentUpload(t *testing.T) {
	ctx := t.Context()
	store := newFakeStore()
	fs := NewFileServer(newFakeOSS(), store)
	owner, id := uuid.New(), uuid.New()
	for range 2 {
		link, err := fs.PrepareSegmentUpload(ctx, owner, id, "part.wav")
		if err != nil || link != "https://oss.example/upload/"+id.String() {
			t.Fatalf("申请上传地址失败: %v", err)
		}
	}
	if len(store.files) != 1 {
		t.Fatal("重复申请创建了多个文件")
	}
	if _, err := fs.PrepareSegmentUpload(ctx, uuid.New(), id, "part.wav"); !errors.Is(err, model.ErrSegmentConflict) {
		t.Errorf("其他用户不应取得地址: %v", err)
	}
	if err := store.MarkReady(ctx, id.String(), 100); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.PrepareSegmentUpload(ctx, owner, id, "part.wav"); !errors.Is(err, model.ErrSegmentConflict) {
		t.Errorf("已完成文件不应重新签名: %v", err)
	}
}
