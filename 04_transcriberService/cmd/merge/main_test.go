package main

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/justyura/vox/04_transcriberService/internal/worker"
	amqp "github.com/rabbitmq/amqp091-go"
)

// 没有切片，Merge 一定会失败。是否 ACK 取决于 03 有没有收到 failed。
func TestHandleDelivery_MergeFailed(t *testing.T) {
	for _, tc := range []struct {
		name      string
		reportErr error
		wantACK   bool
	}{
		{"03 已记录失败，确认消费", nil, true},
		{"03 没有回复，保留消息", errors.New("03 unavailable"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			job := &failedJob{reportErr: tc.reportErr}
			d := amqp.Delivery{
				Acknowledger: job,
				Body:         []byte(`{"job_id":"` + uuid.NewString() + `","segments":[]}`),
			}
			err := handleDelivery(t.Context(), worker.NewMergeWorker(job), d)
			if !job.reported || job.acked != tc.wantACK || (err == nil) != tc.wantACK {
				t.Fatalf("上报 failed=%t，ACK=%t，消费错误=%v", job.reported, job.acked, err)
			}
		})
	}
}

type failedJob struct {
	amqp.Acknowledger
	reportErr error
	reported  bool
	acked     bool
}

func (j *failedJob) Report(_ context.Context, _ uuid.UUID, state string) error {
	if state == "failed" {
		j.reported = true
		return j.reportErr
	}
	return nil
}

func (j *failedJob) Ack(_ uint64, _ bool) error {
	j.acked = true
	return nil
}
