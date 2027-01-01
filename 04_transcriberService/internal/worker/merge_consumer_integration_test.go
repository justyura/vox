//go:build integration

package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	taskpb "github.com/justyura/vox/03_taskService/proto"
	"github.com/justyura/vox/04_transcriberService/internal/transcript"
	amqp "github.com/rabbitmq/amqp091-go"
	"google.golang.org/grpc"
)

// 不直接调用 Handle，而是启动 04 的合并进程，按顺序往真实的 merge 队列发三条消息：
//  1. 损坏的 JSON 不能卡住后面的任务。
//  2. 任务 A 应上传整份转写稿，向 03 上报成功，随后确认消费。
//  3. 任务 B 上报完成时，03 暂不回复。此时中断进程，只有 B 应重新出现在队列里。
func TestMergeConsumer(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	broker, ch := temporaryRabbitMQ(t, ctx)
	a, b := &mergeJob{}, &mergeJob{}
	msgA, msgB := a.message(t), b.message(t)
	tasks := startMergeTaskServer(t, a, b)

	publishMerge(t, ctx, ch, []byte(`{"job_id":`))
	publishMerge(t, ctx, ch, mergeBody(t, msgA))
	bodyB := mergeBody(t, msgB)
	publishMerge(t, ctx, ch, bodyB)
	q, err := ch.QueueInspect("merge")
	if err != nil {
		t.Fatal(err)
	}
	if q.Messages != 3 {
		t.Fatalf("启动消费者前应有 3 条消息，实际为 %d 条", q.Messages)
	}
	t.Log("已向临时 RabbitMQ 的 merge 队列投递坏消息、任务 A 和任务 B")

	// 只提供 RabbitMQ 和 03 地址，合并进程不应依赖 Whisper 模型或云端密钥。
	workerCtx, stopWorker := context.WithCancel(ctx)
	defer stopWorker()
	exited := startMergeConsumer(t, workerCtx, broker, tasks.address)
	select {
	case <-tasks.waiting:
	case err := <-exited:
		t.Fatalf("合并进程提前退出: %v", err)
	case <-ctx.Done():
		t.Fatal("未等到任务 B 的完成上报，请检查 merge 队列、坏消息处理和任务 A 的 ACK")
	}

	q, err = ch.QueueInspect("merge")
	if err != nil {
		t.Fatal(err)
	}
	if q.Consumers != 1 {
		t.Fatalf("应有 1 个消费者订阅 merge，实际 %d 个", q.Consumers)
	}
	stopWorker()
	<-exited
	a.checkSteps(t, "processing", "PUT", "completed")
	b.checkSteps(t, "processing", "PUT", "completed")
	var result transcript.Result
	if err := json.Unmarshal(a.uploaded, &result); err != nil {
		t.Fatalf("任务 A 未上传有效 JSON: %v", err)
	}
	if result.Text != "Ready? Yes. Next." {
		t.Errorf("任务 A 未正确合并两片，得到 %q", result.Text)
	}
	checkUnfinishedDelivery(t, ctx, ch, bodyB)
}

func mergeBody(t *testing.T, msg MergeMessage) []byte {
	t.Helper()
	body, err := json.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func publishMerge(t *testing.T, ctx context.Context, ch *amqp.Channel, body []byte) {
	t.Helper()
	confirmation, err := ch.PublishWithDeferredConfirmWithContext(ctx, "vox.tasks", "merge", true, false, amqp.Publishing{
		ContentType: "application/json", DeliveryMode: amqp.Persistent, Body: body,
	})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := confirmation.WaitContext(ctx); err != nil || !ok {
		t.Fatalf("RabbitMQ 未确认收到测试消息: %v", err)
	}
}

// 队列暂时为空不代表 ACK 成功。断开消费者，检查 RabbitMQ 实际重新投递了哪一条。
func checkUnfinishedDelivery(t *testing.T, ctx context.Context, ch *amqp.Channel, want []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for {
		q, err := ch.QueueInspect("merge")
		if err != nil {
			t.Fatal(err)
		}
		if q.Consumers == 0 && q.Messages > 0 {
			if q.Messages != 1 {
				t.Fatalf("只应留下未确认的 B，队列中实际有 %d 条消息", q.Messages)
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("03 还没有回复，任务 B 却没有重新入队，可能过早 ACK")
		case <-time.After(50 * time.Millisecond):
		}
	}
	d, ok, err := ch.Get("merge", true)
	if err != nil {
		t.Fatal(err)
	}
	if !ok || !d.Redelivered || !bytes.Equal(d.Body, want) {
		t.Error("重新投递的必须是任务 B 的原始消息")
	}
}

// 模拟 03 的 gRPC 接口，复用 Merge Worker 测试中的父任务 ID、阶段和上报顺序检查。
type mergeTaskServer struct {
	taskpb.UnimplementedTaskManagerServer
	address string
	a, b    *mergeJob
	waiting chan struct{}
}

func startMergeTaskServer(t *testing.T, a, b *mergeJob) *mergeTaskServer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tasks := &mergeTaskServer{address: listener.Addr().String(), a: a, b: b, waiting: make(chan struct{}, 1)}
	srv := grpc.NewServer()
	taskpb.RegisterTaskManagerServer(srv, tasks)
	go srv.Serve(listener)
	t.Cleanup(srv.Stop)
	return tasks
}

func (s *mergeTaskServer) UpdateStatus(ctx context.Context, req *taskpb.UpdateStatusRequest) (*taskpb.UpdateStatusResponse, error) {
	if req.TaskId != s.b.parentID {
		return s.a.UpdateStatus(ctx, req)
	}
	reply, err := s.b.UpdateStatus(ctx, req)
	if req.Status == "completed" {
		s.waiting <- struct{}{}
		<-ctx.Done() // 模拟 03 已收到请求、尚未返回成功时，04 进程中断。
		return nil, ctx.Err()
	}
	return reply, err
}

func startMergeConsumer(t *testing.T, ctx context.Context, broker, taskAddr string) <-chan error {
	t.Helper()
	dir := t.TempDir()
	binary := filepath.Join(dir, "merge-worker")
	build := exec.CommandContext(ctx, "go", "build", "-o", binary, "../../cmd/merge")
	// GoLand 的工作目录可能是仓库根目录，按测试文件的位置找到 04 的入口。
	if _, file, _, ok := runtime.Caller(0); ok && filepath.IsAbs(file) {
		build.Dir = filepath.Dir(file)
	}
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("构建 04 合并队列消费者失败: %v\n%s", err, out)
	}
	cmd := exec.CommandContext(ctx, binary)
	cmd.Dir = dir
	cmd.Env = []string{"RABBITMQ_ADDR=" + broker, "TASK_SERVER_ADDR=" + taskAddr}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	return exited
}
