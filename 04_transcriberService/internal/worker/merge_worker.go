package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/google/uuid"
	"github.com/justyura/vox/04_transcriberService/internal/transcript"
)

// 合并消息的 JobID 是父任务 ID，OutputURL 指向整份转写稿。
type MergeMessage struct {
	JobID     uuid.UUID      `json:"job_id"`
	Segments  []MergeSegment `json:"segments"`
	OutputURL string         `json:"output_url"`
}

type MergeSegment struct {
	Index     int    `json:"index"`
	StartMS   int64  `json:"start_ms"`
	EndMS     int64  `json:"end_ms"`
	ResultURL string `json:"result_url"`
}

type MergeWorker struct {
	rp Reporter
}

func NewMergeWorker(rp Reporter) *MergeWorker {
	return &MergeWorker{rp: rp}
}

func (w *MergeWorker) Handle(ctx context.Context, msg MergeMessage) error {
	if err := w.rp.Report(ctx, msg.JobID, "processing"); err != nil {
		return err
	}
	if err := mergeAndUpload(ctx, msg); err != nil {
		if reportErr := w.rp.Report(ctx, msg.JobID, "failed"); reportErr != nil {
			return errors.Join(err, reportErr)
		}
		return errors.Join(ErrMergeFailureReported, err)
	}
	return w.rp.Report(ctx, msg.JobID, "completed")
}

// ErrMergeFailureReported 表示合并失败，但 03 已确认收到 failed，可以结束这条消息。
var ErrMergeFailureReported = errors.New("merge failure reported")

func mergeAndUpload(ctx context.Context, msg MergeMessage) error {
	parts := make([]transcript.Part, len(msg.Segments))
	for i, segment := range msg.Segments {
		result, err := downloadResult(ctx, segment.ResultURL)
		if err != nil {
			return fmt.Errorf("download segment %d: %w", segment.Index, err)
		}
		// 消息里的切片可能乱序，Merge 按原始编号恢复顺序。
		parts[i] = transcript.Part{
			Index:   segment.Index,
			StartMS: segment.StartMS,
			EndMS:   segment.EndMS,
			Result:  result,
		}
	}
	merged, err := transcript.Merge(parts)
	if err != nil {
		return fmt.Errorf("merge: %w", err)
	}
	return uploadResult(ctx, msg.OutputURL, merged)
}

func downloadResult(ctx context.Context, resultURL string) (transcript.Result, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, resultURL, nil)
	if err != nil {
		return transcript.Result{}, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return transcript.Result{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return transcript.Result{}, fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
	}

	// 单片结果只包含文字和时间戳，避免错误的下载地址把整份音频读进内存。
	const maxResultBytes = 8 << 20 // 8 MiB
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResultBytes+1))
	if err != nil {
		return transcript.Result{}, err
	}
	if len(data) > maxResultBytes {
		return transcript.Result{}, errors.New("segment transcript exceeds 8 MiB")
	}

	// 静音片的 text 可以是空字符串，但缺少 text 的 JSON 不能当作转写成功。
	var result struct {
		Text     *string              `json:"text"`
		Segments []transcript.Segment `json:"segments"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return transcript.Result{}, fmt.Errorf("decode transcript: %w", err)
	}
	if result.Text == nil {
		return transcript.Result{}, errors.New("missing transcript text")
	}
	return transcript.Result{Text: *result.Text, Segments: result.Segments}, nil
}
