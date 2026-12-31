//go:build integration

package meta_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	client "github.com/justyura/vox/03_taskService/internal/fileclient"
	"github.com/justyura/vox/03_taskService/internal/meta"
	"github.com/justyura/vox/03_taskService/internal/model"
	"github.com/justyura/vox/03_taskService/internal/service"
)

// 第四条明确发送失败后，新的调度实例应从第四片继续，不能重发前三片。
func TestDispatchSegments_Retry(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	store := meta.NewTestPostgres(t, ctx)
	parent := newTranscodingTask(t, ctx, store)
	queue := &segmentQueue{failAt: 4}
	tasks := service.NewTaskServer(store, &dispatchFiles{owner: parent.UserID}, queue, 300)
	uploads := prepareFiveSegments(t, ctx, tasks, parent.TaskID)
	if err := tasks.DispatchSegments(ctx, parent.TaskID); !errors.Is(err, meta.ErrSegmentDispatchNotReady) {
		t.Fatalf("切片上传未确认时应拒绝派发，得到 %v", err)
	}
	if len(queue.attempts) != 0 {
		t.Fatal("切片上传未确认时不应尝试发送消息")
	}
	if err := tasks.CompleteSegments(ctx, parent.TaskID); err != nil {
		t.Fatal(err)
	}

	var ids []uuid.UUID
	for _, part := range uploads {
		ids = append(ids, part.SegmentID)
	}

	// 首次派发：第 4 条失败，第 5 条还没发。
	if err := tasks.DispatchSegments(ctx, parent.TaskID); err == nil {
		t.Fatal("第 4 条发送失败，派发应返回错误")
	}
	if !slices.Equal(queue.attempts, ids[:queue.failAt]) || len(queue.sent) != queue.failAt-1 {
		t.Fatalf("期望前 3 条成功、第 4 条失败后停止，实际尝试 %v，成功 %d 条", queue.attempts, len(queue.sent))
	}

	remaining := ids[len(queue.sent):]
	// 复用 PostgreSQL，换掉原来的服务和文件客户端，避免靠内存记住派发进度。
	tasks = service.NewTaskServer(store, &dispatchFiles{owner: parent.UserID}, queue, 300)
	if err := tasks.DispatchSegments(ctx, parent.TaskID); err != nil {
		t.Fatalf("恢复派发失败: %v", err)
	}
	if !slices.Equal(queue.attempts[queue.failAt:], remaining) || len(queue.sent) != 5 {
		t.Fatalf("重试应只发送第 4、5 片，实际尝试 %v，累计成功 %d 条", queue.attempts[queue.failAt:], len(queue.sent))
	}
	checkMessages(t, queue.sent, uploads, parent.Language)
	if queue.failedOutput != queue.sent[queue.failAt-1].output {
		t.Error("第 4 片重试应复用原来的结果文件")
	}

	// 全部发完后再重试，不应新增消息。
	attempts := len(queue.attempts)
	if err := tasks.DispatchSegments(ctx, parent.TaskID); err != nil {
		t.Fatal(err)
	}
	if len(queue.attempts) != attempts {
		t.Error("全部派发成功后再次调用不应重发消息")
	}
}

func prepareFiveSegments(t *testing.T, ctx context.Context, tasks *service.TaskServer, taskID uuid.UUID) []model.SegmentUpload {
	t.Helper()
	const lengthMS = 120_000
	var parts []model.Segment
	for i := range 5 {
		start := int64(i) * lengthMS
		parts = append(parts, model.Segment{Index: i, StartMS: start, EndMS: start + lengthMS})
	}
	uploads, err := tasks.PrepareSegments(ctx, taskID, parts)
	if err != nil {
		t.Fatal(err)
	}
	if len(uploads) != 5 {
		t.Fatalf("期望准备 5 片，得到 %d 片", len(uploads))
	}
	return uploads
}

func checkMessages(t *testing.T, sent []segmentMessage, uploads []model.SegmentUpload, language string) {
	t.Helper()
	outputs := make(map[string]bool)
	for i, msg := range sent {
		part := uploads[i]
		if msg.id != part.SegmentID || msg.input != "https://download.invalid/"+part.FileID.String() {
			t.Errorf("第 %d 片的任务 ID 或输入文件错误", i+1)
		}
		if msg.route != "transcribe-long" || msg.language != language {
			t.Errorf("第 %d 片的队列或语言错误", i+1)
		}
		if msg.output == "" || outputs[msg.output] {
			t.Errorf("第 %d 片缺少独立的结果上传地址", i+1)
		}
		outputs[msg.output] = true
	}
}

type segmentMessage struct {
	id                             uuid.UUID
	input, output, route, language string
}

type segmentQueue struct {
	failAt       int
	failedOutput string
	attempts     []uuid.UUID
	sent         []segmentMessage
}

func (q *segmentQueue) Distribute(_ context.Context, id uuid.UUID, input, output, route, language string) error {
	q.attempts = append(q.attempts, id)
	if len(q.attempts) == q.failAt {
		q.failedOutput = output
		return errors.New("模拟 RabbitMQ 发送失败")
	}
	q.sent = append(q.sent, segmentMessage{id, input, output, route, language})
	return nil
}

func (*segmentQueue) Publish(context.Context, string, []byte) error {
	return errors.New("派发单片时不应发送合并消息")
}

type dispatchFiles struct {
	client.FileClient
	owner uuid.UUID
}

func (f *dispatchFiles) SegmentUpload(_ context.Context, owner, id uuid.UUID, _ string) (string, error) {
	if owner != f.owner {
		return "", errors.New("切片用户错误")
	}
	return "https://upload.invalid/" + id.String(), nil
}

func (*dispatchFiles) Complete(context.Context, uuid.UUID, uuid.UUID) (int64, error) {
	return 3840078, nil
}

func (f *dispatchFiles) Download(_ context.Context, owner, input uuid.UUID) (string, error) {
	if owner != f.owner {
		return "", errors.New("转写用户错误")
	}
	return "https://download.invalid/" + input.String(), nil
}
