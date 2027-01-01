//go:build integration

package integration_test

import (
	"testing"

	"github.com/justyura/vox/03_taskService/internal/model"
	taskpb "github.com/justyura/vox/03_taskService/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// 1. 登记切片：06 重发清单可以刷新上传地址，但不能换 ID 或覆盖原来的切点。
func TestPrepareSegments_Retry(t *testing.T) {
	job := newJob(t, testDB(t))
	before := len(job.files.names)

	job.prepare(t, twoSegments())
	first := job.parts
	job.prepare(t, twoSegments())
	for i, part := range first {
		retry := job.parts[i]
		if part.SegmentId != retry.SegmentId || part.FileId != retry.FileId {
			t.Errorf("第 %d 片重试后子任务 ID 或文件 ID 发生变化", i+1)
		}
	}
	if len(job.files.names)-before != 2 || job.files.links.uploads != 4 {
		t.Fatal("两次请求应只登记两个 WAV 文件，但签发四个上传地址")
	}

	changed := twoSegments()
	changed[0].EndMs = 123_000
	_, err := job.requestUploads(changed)
	if status.Code(err) != codes.FailedPrecondition || job.files.links.uploads != 4 {
		t.Fatalf("切点变化应拒绝请求且不再签发地址，得到 %v", err)
	}
}

// 2. 确认上传：无清单或缺片时不能推进；成功后的重复通知不再向 02 确认文件。
func TestCompleteSegments(t *testing.T) {
	db := testDB(t)
	t.Run("缺一片时保留转码阶段，补传后进入转写", func(t *testing.T) {
		job := newJob(t, db)
		job.notifyComplete(t, codes.FailedPrecondition) // 尚未登记任何切片

		job.prepare(t, twoSegments())
		job.files.missing = job.parts[1].FileId
		job.notifyComplete(t, codes.FailedPrecondition)
		job.checkNotDispatched(t)

		job.files.missing = "" // 06 补传第 2 片
		job.notifyComplete(t, codes.OK)
		job.checkParent(t, "transcribe-long", model.StatusPending)
	})

	t.Run("全部确认后重复请求不会再次确认文件", func(t *testing.T) {
		job := newJob(t, db)
		job.prepare(t, twoSegments())
		job.notifyComplete(t, codes.OK)
		job.checkAllDispatched(t)

		calls := job.files.callsToComplete
		job.notifyComplete(t, codes.OK)
		if job.files.callsToComplete != calls {
			t.Error("不应重复确认已上传的 WAV 文件")
		}
	})
}

// 两个 WAV 保留 4 秒重叠，模拟 06 在连续讲话时切片。
func twoSegments() []*taskpb.SegmentRange {
	return []*taskpb.SegmentRange{
		{Index: 0, StartMs: 0, EndMs: 122_000},
		{Index: 1, StartMs: 118_000, EndMs: 240_000},
	}
}

func (j *job) requestUploads(plan []*taskpb.SegmentRange) (*taskpb.PrepareSegmentsResponse, error) {
	return j.rpc.PrepareSegments(j.ctx, &taskpb.PrepareSegmentsRequest{
		TaskId: j.parent.TaskID.String(), Segments: plan,
	})
}

// 每片都要拿到独立的子任务 ID、文件 ID 和上传地址，顺序与清单一致。
func (j *job) prepare(t *testing.T, plan []*taskpb.SegmentRange) {
	t.Helper()
	resp, err := j.requestUploads(plan)
	if err != nil {
		t.Fatal(err)
	}
	j.parts = resp.GetSegments()
	if len(j.parts) != len(plan) {
		t.Fatalf("登记了 %d 片，期望 %d 片", len(j.parts), len(plan))
	}
	ids, files := map[string]bool{}, map[string]bool{}
	for i, p := range j.parts {
		if p.GetIndex() != int32(i) || p.GetSegmentId() == "" || p.GetFileId() == "" || p.GetUploadUrl() == "" {
			t.Fatalf("第 %d 片编号错误或上传信息不完整", i+1)
		}
		if ids[p.SegmentId] || files[p.FileId] {
			t.Fatalf("第 %d 片与前面的切片共用了子任务或文件", i+1)
		}
		ids[p.SegmentId], files[p.FileId] = true, true
	}
}

// 模拟 06：只通知父任务 ID，不传清单，也不替 03 派发消息。
func (j *job) notifyComplete(t *testing.T, want codes.Code) {
	t.Helper()
	req := &taskpb.CompleteSegmentsRequest{TaskId: j.parent.TaskID.String()}
	_, err := j.rpc.CompleteSegments(j.ctx, req)
	if status.Code(err) != want {
		t.Fatalf("上传完成通知应返回 %s，实际 %s（%v）", want, status.Code(err), err)
	}
}
