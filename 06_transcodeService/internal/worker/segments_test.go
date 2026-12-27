package worker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	taskpb "github.com/justyura/vox/03_taskService/proto"
	"github.com/justyura/vox/06_transcodeService/internal/normalizer"
	"github.com/justyura/vox/06_transcodeService/internal/reporter"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

// 06 应把切片时间交给 03，再按返回的编号将文件分别 PUT 到对应地址。
func TestHandle_UploadSegments(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	storage := newFakeStorage(t, []byte("original audio"), "")
	msg := storage.message(120)
	tasks := &segmentTasks{baseURL: storage.URL}
	nm := &segmentNormalizer{fakeNormalizer{dir: dir}}
	worker := NewWorker(nm, reporter.New(tasks, "transcode"))
	if err := worker.Handle(t.Context(), msg); err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(tasks.completed, []string{msg.JobID.String()}) {
		t.Errorf("期望仅确认当前父任务一次，收到 %v", tasks.completed)
	}
	if !slices.Equal(tasks.statuses, []string{"processing"}) {
		t.Errorf("切片上传不能触发整文件完成，实际状态 %v", tasks.statuses)
	}
	want := &taskpb.PrepareSegmentsRequest{
		TaskId: msg.JobID.String(),
		Segments: []*taskpb.SegmentRange{
			{Index: 0, StartMs: 0, EndMs: 117600},
			{Index: 1, StartMs: 117600, EndMs: 242000},
			{Index: 2, StartMs: 238000, EndMs: 360000},
		},
	}
	if len(tasks.requests) != 1 || !proto.Equal(tasks.requests[0], want) {
		t.Errorf("期望向 03 上报一次任务 ID 和三个切片的时间范围，实际收到 %v", tasks.requests)
	}
	uploads := storage.uploads()
	if len(uploads) != 3 {
		t.Errorf("期望上传到三个切片地址，实际收到 %v", uploads)
	}
	for path, content := range map[string]string{
		"/a?sig=one":   "first wav",
		"/b?sig=two":   "second wav",
		"/c?sig=three": "third wav",
	} {
		if got := uploads[path]; len(got) != 1 || got[0] != content {
			t.Errorf("%s 应只收到一次 %q，实际收到 %q", path, content, got)
		}
	}
	if left := listDir(t, dir); len(left) != 0 {
		t.Errorf("留下了临时文件 %v", left)
	}
}

// 模拟已测过的切片算法。第一个切点是静音，第二个切点前后各保留两秒。
type segmentNormalizer struct{ fakeNormalizer }

func (*segmentNormalizer) FindSplitPoints(context.Context, string, time.Duration) ([]normalizer.SplitPoint, error) {
	return []normalizer.SplitPoint{{At: 117600 * time.Millisecond}, {At: 240 * time.Second, NeedsOverlap: true}}, nil
}

func (*segmentNormalizer) SplitAt(_ context.Context, _ string, _ []normalizer.SplitPoint, dir string) ([]normalizer.Segment, error) {
	parts := []normalizer.Segment{
		{Path: filepath.Join(dir, "a.wav"), End: 117600 * time.Millisecond},
		{Path: filepath.Join(dir, "b.wav"), Start: 117600 * time.Millisecond, End: 242 * time.Second},
		{Path: filepath.Join(dir, "c.wav"), Start: 238 * time.Second, End: 360 * time.Second},
	}
	for i, content := range []string{"first wav", "second wav", "third wav"} {
		if err := os.WriteFile(parts[i].Path, []byte(content), 0600); err != nil {
			return nil, err
		}
	}
	return parts, nil
}

type segmentTasks struct {
	taskpb.TaskManagerClient
	baseURL        string
	requests       []*taskpb.PrepareSegmentsRequest
	statuses       []string
	completed      []string
	duplicateIndex bool
}

func (s *segmentTasks) CompleteSegments(_ context.Context, req *taskpb.CompleteSegmentsRequest, _ ...grpc.CallOption) (*taskpb.CompleteSegmentsResponse, error) {
	s.completed = append(s.completed, req.TaskId)
	return &taskpb.CompleteSegmentsResponse{}, nil
}

func (s *segmentTasks) UpdateStatus(_ context.Context, req *taskpb.UpdateStatusRequest, _ ...grpc.CallOption) (*taskpb.UpdateStatusResponse, error) {
	s.statuses = append(s.statuses, req.Status)
	return &taskpb.UpdateStatusResponse{}, nil
}

func (s *segmentTasks) PrepareSegments(_ context.Context, req *taskpb.PrepareSegmentsRequest, _ ...grpc.CallOption) (*taskpb.PrepareSegmentsResponse, error) {
	s.requests = append(s.requests, proto.Clone(req).(*taskpb.PrepareSegmentsRequest))
	// 故意打乱返回顺序，避免 Worker 把响应数组下标当作切片编号。
	resp := &taskpb.PrepareSegmentsResponse{}
	paths := []string{"/a?sig=one", "/b?sig=two", "/c?sig=three"}
	for _, i := range []int{2, 0, 1} {
		resp.Segments = append(resp.Segments, &taskpb.SegmentUpload{
			Index: int32(i), SegmentId: uuid.NewString(), FileId: uuid.NewString(), UploadUrl: s.baseURL + paths[i],
		})
	}
	if s.duplicateIndex {
		resp.Segments[2].Index = 0
	}
	return resp, nil
}

func TestHandle_SegmentFailures(t *testing.T) {
	for _, tc := range []struct {
		name           string
		duplicateIndex bool
		wantPuts       int
	}{
		{"重复编号时不上传", true, 0},
		{"第二片失败后停止上传", false, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("TMPDIR", dir)
			storage := newFakeStorage(t, []byte("original"), "/b")
			tasks := &segmentTasks{baseURL: storage.URL, duplicateIndex: tc.duplicateIndex}
			worker := NewWorker(&segmentNormalizer{fakeNormalizer{dir: dir}}, reporter.New(tasks, "transcode"))
			msg := storage.message(120)
			if err := worker.Handle(t.Context(), msg); err == nil {
				t.Fatal("期望切片上传失败")
			}
			if len(tasks.completed) != 0 {
				t.Error("上传失败不应确认切片")
			}
			if !slices.Equal(tasks.statuses, []string{"processing", "failed"}) {
				t.Errorf("状态上报错误: %v", tasks.statuses)
			}
			puts := 0
			for _, bodies := range storage.uploads() {
				puts += len(bodies)
			}
			if puts != tc.wantPuts {
				t.Errorf("收到 %d 次上传，期望 %d 次", puts, tc.wantPuts)
			}
			if left := listDir(t, dir); len(left) != 0 {
				t.Errorf("留下了临时文件 %v", left)
			}
		})
	}
}

// 用真实 FFmpeg 串联转码、切点检测和切片，短音频仍上传整份 WAV。
func TestHandle_SegmentAudioWithFFmpeg(t *testing.T) {
	for _, tc := range []struct {
		duration  string
		wantFiles int
	}{{"1", 1}, {"25", 3}} {
		t.Run(tc.duration+"s", func(t *testing.T) {
			audio, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=sample_rate=16000:duration="+tc.duration, "-f", "wav", "-").Output()
			if err != nil {
				t.Fatal(err)
			}
			storage := newFakeStorage(t, audio, "")
			tasks := &segmentTasks{baseURL: storage.URL}
			worker := NewWorker(normalizer.New(), reporter.New(tasks, "transcode"))
			msg := storage.message(10)
			if err := worker.Handle(t.Context(), msg); err != nil {
				t.Fatal(err)
			}
			uploaded := storage.uploads()
			if len(uploaded) != tc.wantFiles {
				t.Fatalf("上传了 %d 个文件，期望 %d 个", len(uploaded), tc.wantFiles)
			}
			for path, bodies := range uploaded {
				for _, body := range bodies {
					if len(body) < 44 || body[:4] != "RIFF" {
						t.Errorf("%s 未收到 WAV", path)
					}
				}
			}
			if tc.wantFiles == 1 {
				if len(tasks.completed) != 0 || len(tasks.requests) != 0 {
					t.Error("短音频不应调用切片接口")
				}
				if len(uploaded["/whole.wav"]) != 1 || !slices.Equal(tasks.statuses, []string{"processing", "completed"}) {
					t.Error("短音频应走原流程")
				}
				return
			}
			if len(tasks.requests) != 1 || len(uploaded["/whole.wav"]) != 0 {
				t.Error("长音频应只上传切片")
			}
			if !slices.Equal(tasks.statuses, []string{"processing"}) {
				t.Error("长音频不应上报整文件完成")
			}
		})
	}
}
