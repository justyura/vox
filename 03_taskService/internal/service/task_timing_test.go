package service

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/justyura/vox/03_taskService/internal/model"
)

// Scenario: 03 分别记录转码和转写的等待时间、处理时间。
func TestTaskStageDurations(t *testing.T) {
	// 在模拟时钟里，time.Sleep 直接推进时间。
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		store := &timingStore{fakeStore: newFakeStore(), timestamps: make(map[stageStatus]time.Time)}
		files := newFakeFiles()
		files.completeSize = 32000 * 600
		ts := NewTaskServer(store, files, &fakeQueue{}, 300)

		taskID, err := ts.CreateTask(ctx, uuid.New(), uuid.New(), "transcribe", "en")
		if err != nil {
			t.Fatalf("创建任务失败：%v", err)
		}

		// 转码等 1 秒，处理 2 秒。转码完成时派发转写。
		time.Sleep(time.Second)
		if err := ts.ReportStage(ctx, taskID, "transcode", model.StatusProcessing); err != nil {
			t.Fatalf("转码开始上报失败：%v", err)
		}
		time.Sleep(2 * time.Second)
		if err := ts.ReportStage(ctx, taskID, "transcode", model.StatusCompleted); err != nil {
			t.Fatalf("转码完成上报失败：%v", err)
		}

		// 转写等 3 秒，处理 4 秒。
		time.Sleep(3 * time.Second)
		if err := ts.ReportStage(ctx, taskID, "transcribe-long", model.StatusProcessing); err != nil {
			t.Fatalf("转写开始上报失败：%v", err)
		}
		time.Sleep(4 * time.Second)
		if err := ts.ReportStage(ctx, taskID, "transcribe-long", model.StatusCompleted); err != nil {
			t.Fatalf("转写完成上报失败：%v", err)
		}

		if got := len(store.timestamps); got != 6 {
			t.Fatalf("记录了 %d 个时间点，期望 6 个（每个阶段各有派发、开始、完成）", got)
		}
		checkStageDurations(t, store.timestamps, taskID, "transcode", time.Second, 2*time.Second)
		checkStageDurations(t, store.timestamps, taskID, "transcribe-long", 3*time.Second, 4*time.Second)
	})
}

func checkStageDurations(t *testing.T, timestamps map[stageStatus]time.Time, taskID uuid.UUID, stage string, wantWait, wantProcessing time.Duration) {
	t.Helper()
	dispatched := timestamps[stageStatus{taskID, stage, model.StatusDispatched}]
	started := timestamps[stageStatus{taskID, stage, model.StatusProcessing}]
	completed := timestamps[stageStatus{taskID, stage, model.StatusCompleted}]
	if got := started.Sub(dispatched); got != wantWait {
		t.Errorf("%s 等待耗时 %s，期望 %s", stage, got, wantWait)
	}
	if got := completed.Sub(started); got != wantProcessing {
		t.Errorf("%s 处理耗时 %s，期望 %s", stage, got, wantProcessing)
	}
}

type stageStatus struct {
	taskID uuid.UUID
	stage  string
	status string
}

type timingStore struct {
	*fakeStore
	timestamps map[stageStatus]time.Time
}

func (s *timingStore) UpdateStatus(ctx context.Context, taskID uuid.UUID, stage, status string, at time.Time) error {
	task := s.tasks[taskID]
	if task.Stage == stage && task.Status != model.StatusCompleted {
		switch status {
		case model.StatusDispatched, model.StatusProcessing, model.StatusCompleted:
			s.record(taskID, stage, status, at)
		}
	}
	return s.fakeStore.UpdateStatus(ctx, taskID, stage, status, at)
}

func (s *timingStore) Advance(ctx context.Context, taskID uuid.UUID, fromStage, toStage string, outputFileID uuid.UUID, completedAt, dispatchedAt time.Time) (bool, error) {
	advanced, err := s.fakeStore.Advance(ctx, taskID, fromStage, toStage, outputFileID, completedAt, dispatchedAt)
	if advanced {
		s.record(taskID, fromStage, model.StatusCompleted, completedAt)
		s.record(taskID, toStage, model.StatusDispatched, dispatchedAt)
	}
	return advanced, err
}

func (s *timingStore) record(taskID uuid.UUID, stage, status string, at time.Time) {
	key := stageStatus{taskID, stage, status}
	if _, recorded := s.timestamps[key]; !recorded {
		s.timestamps[key] = at
	}
}
