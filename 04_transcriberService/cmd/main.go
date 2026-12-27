package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/joho/godotenv"
	taskpb "github.com/justyura/vox/03_taskService/proto"
	"github.com/justyura/vox/04_transcriberService/internal/reporter"
	"github.com/justyura/vox/04_transcriberService/internal/transcriber"
	"github.com/justyura/vox/04_transcriberService/internal/worker"
	amqp "github.com/rabbitmq/amqp091-go"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

const queueName = "transcribe-long"

type config struct {
	modelPath string
	taskAddr  string
	rabbitURL string
}

func loadConfig() (config, error) {
	_ = godotenv.Load()

	cfg := config{
		modelPath: os.Getenv("MODEL_PATH"),
		taskAddr:  os.Getenv("TASK_SERVER_ADDR"),
		rabbitURL: os.Getenv("RABBITMQ_ADDR"),
	}

	switch {
	case cfg.modelPath == "":
		return cfg, fmt.Errorf("MODEL_PATH is required")
	case cfg.taskAddr == "":
		return cfg, fmt.Errorf("TASK_SERVER_ADDR is required")
	case cfg.rabbitURL == "":
		return cfg, fmt.Errorf("RABBITMQ_ADDR is required")
	}

	return cfg, nil
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	// transcriber
	ts, err := transcriber.New(cfg.modelPath)
	if err != nil {
		log.Fatalf("failed to load model: %v", err)
	}

	// reporter
	conn, err := grpc.NewClient(cfg.taskAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		log.Fatal("cannot initiate grpc client")
	}
	rp := reporter.New(taskpb.NewTaskManagerClient(conn), queueName)

	w := worker.NewWorker(ts, rp)
	for {
		if err := consume(cfg.rabbitURL, w); err != nil {
			log.Printf("consume %v", err)
		}
		log.Println("connection lost, reconnecting in 5s...")
		time.Sleep(5 * time.Second)
	}
}

func consume(addr string, w *worker.Worker) error {
	mqconn, err := amqp.Dial(addr)
	if err != nil {
		return err
	}
	defer mqconn.Close()
	ch, err := mqconn.Channel()
	if err != nil {
		return err
	}
	if err := ch.Qos(1, 0, false); err != nil {
		return err
	}
	msgs, err := ch.Consume(queueName, "", false, false, false, false, nil)
	if err != nil {
		return err
	}

	log.Println("worker ready, waiting for jobs ... ")
	for d := range msgs {
		var msg worker.TaskMessage
		if err := json.Unmarshal(d.Body, &msg); err != nil {
			log.Printf("bad message, discard: %v", err)
			d.Ack(false)
			continue
		}
		startedAt := time.Now()
		handleErr := w.Handle(context.Background(), msg)
		log.Printf("job %s processing_ms=%d", msg.JobID, time.Since(startedAt).Milliseconds())
		if handleErr != nil {
			log.Printf("job %s failed: %v", msg.JobID, handleErr)
		}
		d.Ack(false)
	}
	return fmt.Errorf("connection lost")
}
