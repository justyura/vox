package model

import "github.com/google/uuid"

// Segment 表示原音频中的一个切片，时间范围包含相邻切片的重叠部分。
type Segment struct {
	Index   int   `json:"index"`
	StartMS int64 `json:"start_ms"`
	EndMS   int64 `json:"end_ms"`
}

// MergeJob 保留父任务的输出文件 ID，各片只提供转写 JSON，不再使用 WAV。
type MergeJob struct {
	TaskID       uuid.UUID
	UserID       uuid.UUID
	OutputFileID uuid.UUID
	Segments     []SegmentResult
}

type SegmentResult struct {
	Segment
	ResultFileID uuid.UUID
	Status       string
}

// SegmentUpload 中两个 ID 持久化，上传地址每次请求时重新签发。
type SegmentUpload struct {
	Index     int
	SegmentID uuid.UUID
	FileID    uuid.UUID
	UploadURL string
}

// SegmentState 用于核对 04 的上报。文件归属和阶段由父任务决定。
type SegmentState struct {
	UserID       uuid.UUID
	ResultFileID uuid.UUID
	Status       string
	ParentStage  string
	ParentStatus string
}

// SegmentJob holds the IDs needed to sign URLs and send one segment to a worker.
type SegmentJob struct {
	SegmentID    uuid.UUID
	InputFileID  uuid.UUID
	ResultFileID uuid.UUID
	UserID       uuid.UUID
	Language     string
}
