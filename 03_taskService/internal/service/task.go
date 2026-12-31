package service

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/justyura/vox/03_taskService/internal/distributor"
	client "github.com/justyura/vox/03_taskService/internal/fileclient"
	"github.com/justyura/vox/03_taskService/internal/meta"
	"github.com/justyura/vox/03_taskService/internal/model"
)

type TaskServer struct {
	st        meta.Store
	fc        client.FileClient
	ds        distributor.Distributor
	threshold int64 // <= threshold → transcribe-short, else transcribe-long
}

func NewTaskServer(st meta.Store, fc client.FileClient, ds distributor.Distributor, threshold int64) *TaskServer {
	return &TaskServer{st: st, fc: fc, ds: ds, threshold: threshold}
}

func (t *TaskServer) CreateTask(ctx context.Context, userID, inputFileID uuid.UUID, taskType string, language string) (uuid.UUID, error) {
	// create task
	taskID := uuid.New()

	stage := taskType
	if taskType == "transcribe" {
		stage = "transcode"
	}

	task := &model.Task{
		TaskID: taskID, UserID: userID, InputFileID: inputFileID,
		Type: taskType, Stage: stage, Language: language, Status: model.StatusPending,
	}

	inputURL, outputURL, outputFileID, err := t.fc.Request(ctx, userID, inputFileID, taskOutputName(taskID))
	if err != nil {
		return taskID, err
	}
	task.OutputFileID = outputFileID
	if err := t.st.Create(ctx, task); err != nil {
		return taskID, err
	}

	// Before sending: a fast worker may report its status before Distribute returns.
	if err := t.st.UpdateStatus(ctx, taskID, stage, model.StatusDispatched, time.Now()); err != nil {
		return taskID, err
	}

	// stage is the routing key
	if err := t.ds.Distribute(ctx, taskID, inputURL, outputURL, stage, language); err != nil {
		_ = t.st.UpdateStatus(ctx, taskID, stage, model.StatusFailed, time.Now())
		return taskID, err
	}
	return taskID, nil
}

func (t *TaskServer) ListTasks(ctx context.Context, userID uuid.UUID) ([]model.Task, error) {
	return t.st.List(ctx, userID)
}

func (t *TaskServer) GetTask(ctx context.Context, taskID uuid.UUID) (model.Task, error) {
	return t.st.Get(ctx, taskID)
}

func (t *TaskServer) ReportStage(ctx context.Context, jobID uuid.UUID, reportedStage, status string) error {
	// 合并只接受父任务 ID。让上报等待可能还没提交的派发事务。
	if reportedStage == "merge" {
		return t.st.UpdateMergeStatus(ctx, jobID, status, t.confirmMergeResult)
	}
	reportedAt := time.Now()
	task, err := t.st.Get(ctx, jobID)
	// 04 原样回传消息里的 job_id，切片消息用的是子任务 ID。
	if errors.Is(err, pgx.ErrNoRows) {
		return t.reportSegment(ctx, jobID, reportedStage, status)
	}
	if err != nil {
		return err
	}
	// Redelivery can produce reports for a stage the task has already left.
	if reportedStage != task.Stage || task.Status == model.StatusCompleted {
		return nil
	}
	if status != model.StatusCompleted {
		return t.st.UpdateStatus(ctx, jobID, reportedStage, status, reportedAt)
	}

	size, err := t.fc.Complete(ctx, task.UserID, task.OutputFileID)
	if err != nil {
		return err
	}

	if task.Stage == "transcode" {
		stage := "transcribe-long"
		if size/32000 <= t.threshold {
			stage = "transcribe-short"
		}
		inputURL, outputURL, outputFileID, err := t.fc.Request(ctx, task.UserID, task.OutputFileID, "result-"+jobID.String()+"-transcribe")
		if err != nil {
			return err
		}
		advanced, err := t.st.Advance(ctx, jobID, reportedStage, stage, outputFileID, reportedAt, time.Now())
		if err != nil || !advanced {
			return err
		}
		if err := t.ds.Distribute(ctx, jobID, inputURL, outputURL, stage, task.Language); err != nil {
			_ = t.st.UpdateStatus(ctx, jobID, stage, model.StatusFailed, time.Now())
			return err
		}
		return nil
	}
	return t.st.UpdateStatus(ctx, jobID, reportedStage, model.StatusCompleted, reportedAt)
}

var ErrTaskActive = errors.New("a task for this file is still running, please retry after a few minutes")

func (t *TaskServer) DeleteByInput(ctx context.Context, userID, inputFileID uuid.UUID) error {
	tasks, err := t.st.ListByInput(ctx, userID, inputFileID)
	if err != nil {
		return err
	}
	for _, task := range tasks {
		if task.Active() {
			return ErrTaskActive
		}
	}

	for _, task := range tasks {
		if err := t.fc.Delete(ctx, userID, task.OutputFileID); err != nil {
			return err
		}

		if task.TranscodedFileID.Valid {
			if err := t.fc.Delete(ctx, userID, task.TranscodedFileID.UUID); err != nil {
				return err
			}
		}
	}
	// remove the rows
	return t.st.DeleteByInput(ctx, userID, inputFileID)
}

// 02 只允许用原文件名刷新同一文件的上传地址。
func taskOutputName(taskID uuid.UUID) string {
	return "result-" + taskID.String()
}
