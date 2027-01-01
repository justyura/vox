package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/joho/godotenv"
	taskpb "github.com/justyura/vox/03_taskService/proto"
	"github.com/justyura/vox/04_transcriberService/internal/reporter"
	"github.com/justyura/vox/04_transcriberService/internal/worker"
	amqp "github.com/rabbitmq/amqp091-go"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

const queueName = "merge"

func main() {
	_ = godotenv.Load()
	taskAddr := os.Getenv("TASK_SERVER_ADDR")
	rabbitAddr := os.Getenv("RABBITMQ_ADDR")
	if taskAddr == "" || rabbitAddr == "" {
		log.Fatal("TASK_SERVER_ADDR and RABBITMQ_ADDR are required")
	}

	conn, err := grpc.NewClient(taskAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()
	rp := reporter.New(taskpb.NewTaskManagerClient(conn), queueName)
	w := worker.NewMergeWorker(rp)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	for ctx.Err() == nil {
		err := consume(ctx, rabbitAddr, w)
		if ctx.Err() != nil {
			return
		}
		log.Printf("merge consumer: %v; reconnecting in 5s", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func consume(ctx context.Context, addr string, w *worker.MergeWorker) error {
	conn, err := amqp.Dial(addr)
	if err != nil {
		return errors.New("cannot connect to RabbitMQ")
	}
	defer conn.Close()
	ch, err := conn.Channel()
	if err != nil {
		return err
	}
	defer ch.Close()
	if err := ch.Qos(1, 0, false); err != nil {
		return err
	}
	// 队列由 03 声明。一次只领一条，关闭自动 ACK。
	deliveries, err := ch.ConsumeWithContext(ctx, queueName, "", false, false, false, false, nil)
	if err != nil {
		return err
	}
	log.Printf("merge worker ready on %q", queueName)
	for d := range deliveries {
		if err := handleDelivery(ctx, w, d); err != nil {
			// 关闭通道后 RabbitMQ 会重新投递尚未 ACK 的消息。
			return err
		}
	}
	return errors.New("merge subscription closed")
}

func handleDelivery(ctx context.Context, w *worker.MergeWorker, d amqp.Delivery) error {
	var msg worker.MergeMessage
	if err := json.Unmarshal(d.Body, &msg); err != nil || msg.JobID == uuid.Nil {
		log.Print("discarding malformed merge message")
		return d.Reject(false)
	}

	started := time.Now()
	err := w.Handle(ctx, msg)
	switch {
	case err == nil:
		log.Printf("merge job %s completed in %d ms", msg.JobID, time.Since(started).Milliseconds())
	case errors.Is(err, worker.ErrMergeFailureReported):
		log.Printf("merge job %s failed; task service notified", msg.JobID)
	default:
		// 03 未确认上报，不 ACK。只记录状态码，避免把预签名地址写进日志。
		return fmt.Errorf("merge job %s: status report not confirmed (%s)", msg.JobID, status.Code(err))
	}
	return d.Ack(false)
}
