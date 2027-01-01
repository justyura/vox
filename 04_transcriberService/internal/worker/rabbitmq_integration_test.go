//go:build integration

package worker

import (
	"context"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	amqp "github.com/rabbitmq/amqp091-go"
)

// 每次测试独占一个临时 RabbitMQ，不向开发环境的 merge 队列投递或取走消息。
func temporaryRabbitMQ(t *testing.T, ctx context.Context) (string, *amqp.Channel) {
	t.Helper()
	user, password := uuid.NewString(), uuid.NewString()
	cmd := exec.CommandContext(ctx, "docker", "run", "--rm", "-d", "-p", "127.0.0.1::5672",
		"-e", "RABBITMQ_DEFAULT_USER", "-e", "RABBITMQ_DEFAULT_PASS", "rabbitmq:management-alpine")
	cmd.Env = append(os.Environ(), "RABBITMQ_DEFAULT_USER="+user, "RABBITMQ_DEFAULT_PASS="+password)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("临时 RabbitMQ 启动失败，请检查 Docker: %v", err)
	}
	id := strings.TrimSpace(string(out))
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := exec.CommandContext(cleanup, "docker", "stop", id).Run(); err != nil {
			t.Errorf("停止临时 RabbitMQ 失败: %v", err)
		}
	})

	port, err := exec.CommandContext(ctx, "docker", "port", id, "5672/tcp").Output()
	if err != nil {
		t.Fatal(err)
	}
	addr := url.URL{Scheme: "amqp", Host: strings.TrimSpace(string(port)), User: url.UserPassword(user, password)}
	var conn *amqp.Connection
	for {
		conn, err = amqp.Dial(addr.String())
		if err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("临时 RabbitMQ 未就绪")
		case <-time.After(200 * time.Millisecond):
		}
	}
	t.Cleanup(func() { conn.Close() })
	ch, err := conn.Channel()
	if err != nil {
		t.Fatal(err)
	}

	// 按 03 的真实路由声明队列和绑定，消费者只需接单。
	if err := ch.ExchangeDeclare("vox.tasks", "direct", true, false, false, false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ch.QueueDeclare("merge", true, false, false, false, nil); err != nil {
		t.Fatal(err)
	}
	if err := ch.QueueBind("merge", "merge", "vox.tasks", false, nil); err != nil {
		t.Fatal(err)
	}
	// 仅测试发布端等待 broker 确认，确保检查队列时三条消息已全部入队。
	if err := ch.Confirm(false); err != nil {
		t.Fatal(err)
	}
	return addr.String(), ch
}
