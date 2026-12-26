package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/justyura/vox/01_apiService/internal/meta"
	"github.com/justyura/vox/01_apiService/internal/model"
	filepb "github.com/justyura/vox/02_fileService/proto"
	taskpb "github.com/justyura/vox/03_taskService/proto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const testSecret = "test-secret"

// Feature: 账号 — 用户能注册、登录，并带着 token 被系统认出来

// Scenario: 注册 → 先输错密码、再输对 → 带 token 问"我是谁"
func TestAccount(t *testing.T) {
	// Given: 一个空的系统
	r := newRouter(newFakeStore(), newFakeFileClient(), newFakeTaskClient())

	// When: 用 a@b.com / secret123 注册
	// Then: 200，有 token
	rec := do(r, "POST", "/api/v1/signup", form("email", "a@b.com", "password", "secret123"), "")
	if rec.Code != 200 {
		t.Fatalf("注册: 状态码 %d, 想要 200, 返回 %s", rec.Code, rec.Body)
	}
	if readToken(t, rec) == "" {
		t.Fatalf("注册: 返回里没有 token: %s", rec.Body)
	}

	// When: 用错误的密码登录
	// Then: 401
	rec = do(r, "POST", "/api/v1/login", form("email", "a@b.com", "password", "wrong"), "")
	if rec.Code != 401 {
		t.Fatalf("密码错误: 状态码 %d, 想要 401, 返回 %s", rec.Code, rec.Body)
	}

	// When: 用正确的密码登录
	// Then: 200，有 token
	rec = do(r, "POST", "/api/v1/login", form("email", "a@b.com", "password", "secret123"), "")
	if rec.Code != 200 {
		t.Fatalf("登录: 状态码 %d, 想要 200, 返回 %s", rec.Code, rec.Body)
	}
	token := readToken(t, rec)
	if token == "" {
		t.Fatalf("登录: 返回里没有 token: %s", rec.Body)
	}

	// When: 带着 token 问"我是谁"
	// Then: 200，是 a@b.com
	rec = do(r, "GET", "/api/v1/whoami", nil, token)
	if rec.Code != 200 {
		t.Fatalf("whoami: 状态码 %d, 想要 200, 返回 %s", rec.Code, rec.Body)
	}
	var who struct {
		Email string `json:"email"`
	}
	decode(t, rec, &who)
	if who.Email != "a@b.com" {
		t.Errorf("whoami: email 得到 %s, 想要 a@b.com", who.Email)
	}
}

// Scenario: 邮箱不区分大小写，A@B.com 和 a@b.com 是同一个人
func TestEmailIgnoresCase(t *testing.T) {
	// Given: 一个空的系统
	r := newRouter(newFakeStore(), newFakeFileClient(), newFakeTaskClient())

	// When: 用 A@B.com 注册
	// Then: 200
	rec := do(r, "POST", "/api/v1/signup", form("email", "A@B.com", "password", "secret123"), "")
	if rec.Code != 200 {
		t.Fatalf("注册: 状态码 %d, 想要 200, 返回 %s", rec.Code, rec.Body)
	}

	// When: 用 a@b.com 登录
	// Then: 200，认出是同一个人
	rec = do(r, "POST", "/api/v1/login", form("email", "a@b.com", "password", "secret123"), "")
	if rec.Code != 200 {
		t.Errorf("小写登录: 状态码 %d, 想要 200, 返回 %s", rec.Code, rec.Body)
	}

	// When: 用 a@b.com 再注册一次
	// Then: 409，已经存在
	rec = do(r, "POST", "/api/v1/signup", form("email", "a@b.com", "password", "other"), "")
	if rec.Code != 409 {
		t.Errorf("小写再注册: 状态码 %d, 想要 409, 返回 %s", rec.Code, rec.Body)
	}
}

// Scenario: 登录时数据库出错，返回 500，不能说成密码错误
func TestLogin_DatabaseDown(t *testing.T) {
	// Given: 数据库挂了
	store := newFakeStore()
	store.getErr = errors.New("database down")
	r := newRouter(store, newFakeFileClient(), newFakeTaskClient())

	// When: 用户登录
	rec := do(r, "POST", "/api/v1/login", form("email", "a@b.com", "password", "secret123"), "")

	// Then: 500
	if rec.Code != 500 {
		t.Errorf("登录: 状态码 %d, 想要 500, 返回 %s", rec.Code, rec.Body)
	}
}

// Scenario: 用没注册过的邮箱登录，返回 401
func TestLogin_UnknownEmail(t *testing.T) {
	// Given: 一个空的系统
	r := newRouter(newFakeStore(), newFakeFileClient(), newFakeTaskClient())

	// When: 用没注册过的邮箱登录
	rec := do(r, "POST", "/api/v1/login", form("email", "nobody@b.com", "password", "secret123"), "")

	// Then: 401
	if rec.Code != 401 {
		t.Errorf("登录: 状态码 %d, 想要 401, 返回 %s", rec.Code, rec.Body)
	}
}

// Feature: 文件 — 用户上传、查看、下载、删除自己的文件；01 只负责认人和转话给 02

// Scenario: 申请上传 talk.mp3 → 完成 → 列表里有它 → 拿到下载地址 → 删除
// 每一步转给 02 的 user_id 都必须是 token 里的那个人
func TestFiles(t *testing.T) {
	// Given: a@b.com 已登录；02、03 是假的
	store := newFakeStore()
	files := newFakeFileClient()
	tasks := newFakeTaskClient()
	r := newRouter(store, files, tasks)
	token, userID := signup(t, r, store)

	// When: 申请上传 talk.mp3
	// Then: 200，有 file_id 和 upload_url；转给 02 的 user_id 是 token 里的
	rec := do(r, "POST", "/api/v1/upload", form("filename", "talk.mp3"), token)
	if rec.Code != 200 {
		t.Fatalf("申请上传: 状态码 %d, 想要 200, 返回 %s", rec.Code, rec.Body)
	}
	var up struct {
		FileID    string `json:"file_id"`
		UploadURL string `json:"upload_url"`
	}
	decode(t, rec, &up)
	if up.FileID == "" || up.UploadURL == "" {
		t.Fatalf("申请上传: 缺 file_id 或 upload_url: %s", rec.Body)
	}
	if files.lastUserID != userID {
		t.Errorf("申请上传: 转给 02 的 user_id 是 %s, 想要 token 里的 %s", files.lastUserID, userID)
	}

	// When: 告诉服务器传完了
	// Then: 200，size 是 1234
	rec = do(r, "POST", "/api/v1/files/"+up.FileID+"/complete", nil, token)
	if rec.Code != 200 {
		t.Fatalf("完成上传: 状态码 %d, 想要 200, 返回 %s", rec.Code, rec.Body)
	}
	var done struct {
		Size int64 `json:"size"`
	}
	decode(t, rec, &done)
	if done.Size != 1234 {
		t.Errorf("完成上传: size 得到 %d, 想要 1234", done.Size)
	}
	if files.lastUserID != userID {
		t.Errorf("完成上传: 转给 02 的 user_id 是 %s, 想要 %s", files.lastUserID, userID)
	}

	// When: 看我的文件列表
	// Then: 200，里面只有 talk.mp3
	rec = do(r, "GET", "/api/v1/listfiles", nil, token)
	if rec.Code != 200 {
		t.Fatalf("文件列表: 状态码 %d, 想要 200, 返回 %s", rec.Code, rec.Body)
	}
	var list struct {
		Files []*filepb.FileInfo `json:"files"`
	}
	decode(t, rec, &list)
	if len(list.Files) != 1 || list.Files[0].FileName != "talk.mp3" {
		t.Errorf("文件列表: 得到 %s, 想要只有 talk.mp3", rec.Body)
	}
	if files.lastUserID != userID {
		t.Errorf("文件列表: 转给 02 的 user_id 是 %s, 想要 %s", files.lastUserID, userID)
	}

	// When: 下载
	// Then: 200，有 download_url
	rec = do(r, "GET", "/api/v1/download/"+up.FileID, nil, token)
	if rec.Code != 200 {
		t.Fatalf("下载: 状态码 %d, 想要 200, 返回 %s", rec.Code, rec.Body)
	}
	var dl struct {
		DownloadURL string `json:"download_url"`
	}
	decode(t, rec, &dl)
	if dl.DownloadURL == "" {
		t.Errorf("下载: 返回里没有 download_url: %s", rec.Body)
	}
	if files.lastUserID != userID {
		t.Errorf("下载: 转给 02 的 user_id 是 %s, 想要 %s", files.lastUserID, userID)
	}

	// When: 删除
	// Then: 204，02 里文件没了，03 里它的任务也删了
	rec = do(r, "DELETE", "/api/v1/files/"+up.FileID, nil, token)
	if rec.Code != 204 {
		t.Fatalf("删除: 状态码 %d, 想要 204, 返回 %s", rec.Code, rec.Body)
	}
	if len(files.files) != 0 {
		t.Errorf("删除: 02 里还剩 %d 个文件, 想要 0 个", len(files.files))
	}
	if files.lastUserID != userID {
		t.Errorf("删除: 转给 02 的 user_id 是 %s, 想要 %s", files.lastUserID, userID)
	}
	if tasks.deletedInput != up.FileID {
		t.Errorf("删除: 转给 03 删除任务的文件是 %q, 想要 %s", tasks.deletedInput, up.FileID)
	}
}

// Scenario: 02 说为什么失败，01 用对应的状态码告诉用户
func TestFiles_Errors(t *testing.T) {
	tests := []struct {
		method string
		path   string
		code   codes.Code // 02 返回的错误码
		want   int        // 用户看到的状态码
	}{
		{"GET", "/api/v1/download/file-1", codes.InvalidArgument, 400},
		{"GET", "/api/v1/download/file-1", codes.NotFound, 404},
		{"GET", "/api/v1/download/file-1", codes.Internal, 500},

		{"POST", "/api/v1/files/file-1/complete", codes.InvalidArgument, 400},
		{"POST", "/api/v1/files/file-1/complete", codes.NotFound, 404},
		{"POST", "/api/v1/files/file-1/complete", codes.FailedPrecondition, 409},
		{"POST", "/api/v1/files/file-1/complete", codes.Internal, 500},

		{"DELETE", "/api/v1/files/file-1", codes.InvalidArgument, 400},
		{"DELETE", "/api/v1/files/file-1", codes.NotFound, 404},
		{"DELETE", "/api/v1/files/file-1", codes.Internal, 500},
	}

	store := newFakeStore()
	files := newFakeFileClient()
	r := newRouter(store, files, newFakeTaskClient())
	token, _ := signup(t, r, store)

	for _, tt := range tests {
		files.err = status.Error(tt.code, "error from 02")
		rec := do(r, tt.method, tt.path, nil, token)
		if rec.Code != tt.want {
			t.Errorf("%s %s, 02 返回 %s: 状态码 %d, 想要 %d", tt.method, tt.path, tt.code, rec.Code, tt.want)
		}
	}
}

// Scenario: 删文件要先让 03 删任务，03 说不行时，文件不能删
func TestDeleteFile_TaskErrors(t *testing.T) {
	tests := []struct {
		code codes.Code // 03 返回的错误码
		want int        // 用户看到的状态码
	}{
		{codes.InvalidArgument, 400},
		{codes.FailedPrecondition, 409}, // 任务还在跑
		{codes.Internal, 500},
	}

	store := newFakeStore()
	files := newFakeFileClient()
	tasks := newFakeTaskClient()
	r := newRouter(store, files, tasks)
	token, _ := signup(t, r, store)
	files.files["file-1"] = &filepb.FileInfo{FileId: "file-1"}

	for _, tt := range tests {
		tasks.deleteErr = status.Error(tt.code, "error from 03")
		rec := do(r, "DELETE", "/api/v1/files/file-1", nil, token)
		if rec.Code != tt.want {
			t.Errorf("03 返回 %s: 状态码 %d, 想要 %d", tt.code, rec.Code, tt.want)
		}
		if len(files.files) != 1 {
			t.Fatalf("03 返回 %s: 文件被删掉了", tt.code)
		}
	}
}

// Feature: 任务 — 用户建转写任务、查看任务；01 只负责认人和转话给 03

// Scenario: 建转写任务 → 列表里有它 → 能查到它
// 转给 03 的 user_id 必须是 token 里的那个人
func TestTasks(t *testing.T) {
	// Given: a@b.com 已登录；03 是假的
	store := newFakeStore()
	tasks := newFakeTaskClient()
	r := newRouter(store, newFakeFileClient(), tasks)
	token, userID := signup(t, r, store)

	// When: 建一个转写任务（file-1，en）
	// Then: 200，有 task_id；参数和 token 里的 user_id 原样转给 03
	body := `{"input_file_id":"file-1","type":"transcribe","language":"en"}`
	rec := doJSON(r, "POST", "/api/v1/tasks", body, token)
	if rec.Code != 200 {
		t.Fatalf("建任务: 状态码 %d, 想要 200, 返回 %s", rec.Code, rec.Body)
	}
	var created struct {
		TaskID string `json:"task_id"`
	}
	decode(t, rec, &created)
	if created.TaskID == "" {
		t.Fatalf("建任务: 返回里没有 task_id: %s", rec.Body)
	}
	got := tasks.created
	if got.UserId != userID || got.InputFileId != "file-1" || got.Type != "transcribe" || got.Language != "en" {
		t.Errorf("建任务: 转给 03 的是 %+v, 想要 user=%s file-1 transcribe en", got, userID)
	}

	// When: 看我的任务列表
	// Then: 200，里面只有它
	rec = do(r, "GET", "/api/v1/tasks", nil, token)
	if rec.Code != 200 {
		t.Fatalf("任务列表: 状态码 %d, 想要 200, 返回 %s", rec.Code, rec.Body)
	}
	var list struct {
		Tasks []*taskpb.Task `json:"tasks"`
	}
	decode(t, rec, &list)
	if len(list.Tasks) != 1 || list.Tasks[0].TaskId != created.TaskID {
		t.Errorf("任务列表: 得到 %s, 想要只有 %s", rec.Body, created.TaskID)
	}
	if tasks.listedUser != userID {
		t.Errorf("任务列表: 转给 03 的 user_id 是 %s, 想要 %s", tasks.listedUser, userID)
	}

	// When: 查这个任务
	// Then: 200，就是它
	rec = do(r, "GET", "/api/v1/tasks/"+created.TaskID, nil, token)
	if rec.Code != 200 {
		t.Fatalf("查任务: 状态码 %d, 想要 200, 返回 %s", rec.Code, rec.Body)
	}
	var one struct {
		Task *taskpb.Task `json:"task"`
	}
	decode(t, rec, &one)
	if one.Task == nil || one.Task.TaskId != created.TaskID {
		t.Errorf("查任务: 得到 %s, 想要 %s", rec.Body, created.TaskID)
	}

	// When: 查一个不存在的任务
	// Then: 404
	rec = do(r, "GET", "/api/v1/tasks/no-such-task", nil, token)
	if rec.Code != 404 {
		t.Errorf("查不存在的任务: 状态码 %d, 想要 404, 返回 %s", rec.Code, rec.Body)
	}
}

// Scenario: 03 说为什么失败，01 用对应的状态码告诉用户
func TestTasks_Errors(t *testing.T) {
	tests := []struct {
		method string
		path   string
		code   codes.Code // 03 返回的错误码
		want   int        // 用户看到的状态码
	}{
		{"POST", "/api/v1/tasks", codes.InvalidArgument, 400},
		{"POST", "/api/v1/tasks", codes.NotFound, 404}, // 要转写的文件不存在
		{"POST", "/api/v1/tasks", codes.Internal, 500},

		{"GET", "/api/v1/tasks/task-1", codes.InvalidArgument, 400},
		{"GET", "/api/v1/tasks/task-1", codes.NotFound, 404},
		{"GET", "/api/v1/tasks/task-1", codes.Internal, 500},
	}

	store := newFakeStore()
	tasks := newFakeTaskClient()
	r := newRouter(store, newFakeFileClient(), tasks)
	token, _ := signup(t, r, store)

	for _, tt := range tests {
		tasks.err = status.Error(tt.code, "error from 03")
		body := strings.NewReader(`{"input_file_id":"file-1","type":"transcribe"}`)
		rec := do(r, tt.method, tt.path, body, token)
		if rec.Code != tt.want {
			t.Errorf("%s %s, 03 返回 %s: 状态码 %d, 想要 %d", tt.method, tt.path, tt.code, rec.Code, tt.want)
		}
	}
}

// Scenario: 建任务的参数不对，把 03 说的原因告诉用户
func TestCreateTask_BadRequestReason(t *testing.T) {
	// Given: 03 说任务类型不支持
	store := newFakeStore()
	tasks := newFakeTaskClient()
	tasks.err = status.Error(codes.InvalidArgument, "unsupported task type")
	r := newRouter(store, newFakeFileClient(), tasks)
	token, _ := signup(t, r, store)

	// When: 建一个类型是 abc 的任务
	rec := doJSON(r, "POST", "/api/v1/tasks", `{"input_file_id":"file-1","type":"abc"}`, token)

	// Then: 400，用户能看到原因
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "unsupported task type") {
		t.Errorf("建任务: 状态码 %d, 返回 %s, 想要 400 和 unsupported task type", rec.Code, rec.Body)
	}
}

// 工具函数

// fakeStore：用 map 代替 postgres，key 是邮箱。getErr 不为空时，查用户会出错
type fakeStore struct {
	users  map[string]*model.User
	getErr error
}

func newFakeStore() *fakeStore {
	return &fakeStore{users: map[string]*model.User{}}
}

func (s *fakeStore) CreateUser(ctx context.Context, u *model.User) error {
	if _, ok := s.users[u.Email]; ok {
		return meta.ErrUserExists
	}
	s.users[u.Email] = u
	return nil
}

// 和 postgres 版本一样：找不到时返回 nil, nil
func (s *fakeStore) GetUserByEmail(ctx context.Context, email string) (*model.User, error) {
	if s.getErr != nil {
		return nil, s.getErr
	}
	return s.users[email], nil
}

// fakeFileClient：假的 02 服务。用 map 存文件，并记下最近一次收到的 user_id。
// err 不为空时，下载、完成上传、删除都返回它。
// 嵌入 interface，没用到的 gRPC 方法不用写。
type fakeFileClient struct {
	filepb.FileManagerClient
	files      map[string]*filepb.FileInfo
	lastUserID string
	err        error
}

func newFakeFileClient() *fakeFileClient {
	return &fakeFileClient{files: map[string]*filepb.FileInfo{}}
}

func (f *fakeFileClient) Upload(ctx context.Context, req *filepb.UploadRequest, opts ...grpc.CallOption) (*filepb.UploadReply, error) {
	f.lastUserID = req.UserId
	f.files["file-1"] = &filepb.FileInfo{FileId: "file-1", Owner: req.UserId, FileName: req.Filename}
	return &filepb.UploadReply{FileId: "file-1", UploadUrl: "https://oss.example/upload/file-1"}, nil
}

func (f *fakeFileClient) CompleteUpload(ctx context.Context, req *filepb.CompleteUploadRequest, opts ...grpc.CallOption) (*filepb.CompleteUploadReply, error) {
	f.lastUserID = req.UserId
	return &filepb.CompleteUploadReply{Size: 1234}, f.err
}

func (f *fakeFileClient) ListFiles(ctx context.Context, req *filepb.ListFilesRequest, opts ...grpc.CallOption) (*filepb.ListFilesReply, error) {
	f.lastUserID = req.UserId
	reply := &filepb.ListFilesReply{}
	for _, file := range f.files {
		if file.Owner == req.UserId {
			reply.Files = append(reply.Files, file)
		}
	}
	return reply, nil
}

func (f *fakeFileClient) Download(ctx context.Context, req *filepb.DownloadRequest, opts ...grpc.CallOption) (*filepb.DownloadReply, error) {
	f.lastUserID = req.UserId
	return &filepb.DownloadReply{DownloadUrl: "https://oss.example/download/" + req.FileId}, f.err
}

func (f *fakeFileClient) DeleteFile(ctx context.Context, req *filepb.DeleteFileRequest, opts ...grpc.CallOption) (*filepb.DeleteFileReply, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.lastUserID = req.UserId
	delete(f.files, req.FileId)
	return &filepb.DeleteFileReply{}, nil
}

// fakeTaskClient：假的 03 服务。用 map 存任务，并记下收到的请求。
type fakeTaskClient struct {
	taskpb.TaskManagerClient
	tasks        map[string]*taskpb.Task
	created      *taskpb.CreateTaskRequest
	listedUser   string
	deletedInput string
	deleteErr    error
	err          error // 建任务、查任务时返回
}

func newFakeTaskClient() *fakeTaskClient {
	return &fakeTaskClient{tasks: map[string]*taskpb.Task{}}
}

func (f *fakeTaskClient) CreateTask(ctx context.Context, req *taskpb.CreateTaskRequest, opts ...grpc.CallOption) (*taskpb.CreateTaskResponse, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.created = req
	f.tasks["task-1"] = &taskpb.Task{TaskId: "task-1", UserId: req.UserId, InputFileId: req.InputFileId, Type: req.Type}
	return &taskpb.CreateTaskResponse{TaskId: "task-1"}, nil
}

func (f *fakeTaskClient) ListTasks(ctx context.Context, req *taskpb.ListTasksRequest, opts ...grpc.CallOption) (*taskpb.ListTasksResponse, error) {
	f.listedUser = req.UserId
	reply := &taskpb.ListTasksResponse{}
	for _, task := range f.tasks {
		if task.UserId == req.UserId {
			reply.Tasks = append(reply.Tasks, task)
		}
	}
	return reply, nil
}

func (f *fakeTaskClient) GetTask(ctx context.Context, req *taskpb.GetTaskRequest, opts ...grpc.CallOption) (*taskpb.GetTaskResponse, error) {
	if f.err != nil {
		return nil, f.err
	}
	task, ok := f.tasks[req.TaskId]
	if !ok {
		return nil, status.Error(codes.NotFound, "task not found")
	}
	return &taskpb.GetTaskResponse{Task: task}, nil
}

func (f *fakeTaskClient) DeleteTasksByInput(ctx context.Context, req *taskpb.DeleteTasksByInputRequest, opts ...grpc.CallOption) (*taskpb.DeleteTasksByInputResponse, error) {
	f.deletedInput = req.InputFileId
	return &taskpb.DeleteTasksByInputResponse{}, f.deleteErr
}

// newRouter 照着 cmd/main.go 接上所有路由
func newRouter(store meta.Store, files filepb.FileManagerClient, tasks taskpb.TaskManagerClient) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api/v1")
	api.POST("/signup", SignUp(store, testSecret))
	api.POST("/login", Login(store, testSecret))

	authorized := api.Group("/")
	authorized.Use(Auth(testSecret))
	authorized.GET("/whoami", Whoami())
	authorized.POST("/upload", Upload(files))
	authorized.POST("/files/:fileid/complete", CompleteUpload(files))
	authorized.DELETE("/files/:fileid", DeleteFile(files, tasks))
	authorized.GET("/download/:fileid", Download(files))
	authorized.GET("/listfiles", ListFiles(files))
	authorized.POST("/tasks", CreateTask(tasks))
	authorized.GET("/tasks", ListTasks(tasks))
	authorized.GET("/tasks/:taskid", GetTask(tasks))
	return r
}

// signup 注册 a@b.com，返回 token 和这个用户的 id
func signup(t *testing.T, r *gin.Engine, store *fakeStore) (string, string) {
	t.Helper()
	rec := do(r, "POST", "/api/v1/signup", form("email", "a@b.com", "password", "secret123"), "")
	if rec.Code != 200 {
		t.Fatalf("注册: 状态码 %d, 返回 %s", rec.Code, rec.Body)
	}
	return readToken(t, rec), store.users["a@b.com"].ID.String()
}

// form 把 "k1", "v1", "k2", "v2" 拼成表单内容
func form(kv ...string) *strings.Reader {
	v := url.Values{}
	for i := 0; i < len(kv); i += 2 {
		v.Set(kv[i], kv[i+1])
	}
	return strings.NewReader(v.Encode())
}

// do 发一个表单请求，返回录下来的响应。token 不为空时带上 Authorization 头
func do(r *gin.Engine, method, path string, body *strings.Reader, token string) *httptest.ResponseRecorder {
	var req *http.Request
	if body == nil {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, body)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

// doJSON 发一个 JSON 请求，带上 token
func doJSON(r *gin.Engine, method, path, body, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

// decode 把返回的 JSON 解到 v 里
func decode(t *testing.T, rec *httptest.ResponseRecorder, v any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatalf("返回的不是 JSON: %v, 内容 %s", err, rec.Body)
	}
}

// readToken 从返回的 JSON 里取出 token
func readToken(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var resp struct {
		Token string `json:"token"`
	}
	decode(t, rec, &resp)
	return resp.Token
}
