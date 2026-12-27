package worker

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/justyura/vox/06_transcodeService/internal/normalizer"
)

type TaskMessage struct {
	JobID          uuid.UUID `json:"job_id"`
	InputURL       string    `json:"input_url"`
	OutputURL      string    `json:"output_url"`
	Language       string    `json:"language"`
	SegmentSeconds int32     `json:"segment_seconds,omitempty"` // 0 沿用整文件上传
}

type Worker struct {
	nm Normalizer
	rp Reporter
}

type Normalizer interface {
	FindSplitPoints(context.Context, string, time.Duration) ([]normalizer.SplitPoint, error)
	SplitAt(context.Context, string, []normalizer.SplitPoint, string) ([]normalizer.Segment, error)
	Normalize(ctx context.Context, src string) (dstPath string, err error)
}

type Reporter interface {
	CompleteSegments(ctx context.Context, jobID uuid.UUID) error
	PrepareSegments(ctx context.Context, jobID uuid.UUID, parts []normalizer.Segment) ([]string, error)
	Report(ctx context.Context, jobID uuid.UUID, status string) error
}

func NewWorker(nm Normalizer, rp Reporter) *Worker {
	return &Worker{
		nm: nm,
		rp: rp,
	}
}

func (w *Worker) Handle(ctx context.Context, msg TaskMessage) error {
	if err := w.rp.Report(ctx, msg.JobID, "processing"); err != nil {
		return fmt.Errorf("report processing: %w", err)
	}
	segmented, err := w.process(ctx, msg)
	if err != nil {
		w.rp.Report(ctx, msg.JobID, "failed")
		return err
	}
	if segmented {
		// 普通 completed 会让 03 确认整份 WAV，不适用于切片。
		return w.rp.CompleteSegments(ctx, msg.JobID)
	}
	return w.rp.Report(ctx, msg.JobID, "completed")
}

// 返回值表示上传的是多个切片还是单个 WAV。
func (w *Worker) process(ctx context.Context, msg TaskMessage) (bool, error) {
	if msg.SegmentSeconds < 0 {
		return false, fmt.Errorf("invalid segment_seconds: %d", msg.SegmentSeconds)
	}
	src, err := downloadToTemp(msg.InputURL)
	if err != nil {
		return false, fmt.Errorf("download: %w", err)
	}
	defer os.Remove(src)
	dst, err := w.nm.Normalize(ctx, src)
	if err != nil {
		return false, fmt.Errorf("transcode: %w", err)
	}
	defer os.Remove(dst)
	if msg.SegmentSeconds > 0 {
		points, err := w.nm.FindSplitPoints(ctx, dst, time.Duration(msg.SegmentSeconds)*time.Second)
		if err != nil {
			return false, fmt.Errorf("find split points: %w", err)
		}
		if len(points) > 0 {
			return true, w.uploadSegments(ctx, msg.JobID, dst, points)
		}
	}
	return false, uploadFile(ctx, msg.OutputURL, dst)
}

func (w *Worker) uploadSegments(ctx context.Context, id uuid.UUID, src string, points []normalizer.SplitPoint) error {
	dir, err := os.MkdirTemp("", "transcode-parts-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	parts, err := w.nm.SplitAt(ctx, src, points, dir)
	if err != nil {
		return fmt.Errorf("split: %w", err)
	}
	if len(parts) != len(points)+1 {
		return fmt.Errorf("unexpected segment count: %d", len(parts))
	}
	urls, err := w.rp.PrepareSegments(ctx, id, parts)
	if err != nil {
		return fmt.Errorf("prepare segments: %w", err)
	}
	if len(urls) != len(parts) {
		return fmt.Errorf("got %d upload URLs for %d segments", len(urls), len(parts))
	}
	for i, part := range parts {
		if err := uploadFile(ctx, urls[i], part.Path); err != nil {
			return fmt.Errorf("segment %d: %w", i, err)
		}
	}
	return nil
}

func uploadFile(ctx context.Context, targetURL, dst string) error {
	f, err := os.Open(dst)
	if err != nil {
		return fmt.Errorf("open result: %w", err)
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return fmt.Errorf("read result status: %w", err)
	}

	if err := upload(ctx, targetURL, f, fi.Size()); err != nil {
		return fmt.Errorf("upload: %w", err)
	}
	return nil
}

func downloadToTemp(url string) (string, error) {
	resp, err := http.Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download got status: %d", resp.StatusCode)
	}

	tmp, err := os.CreateTemp("", "job-*.wav")
	if err != nil {
		return "", err
	}
	defer tmp.Close()

	if _, err := io.Copy(tmp, resp.Body); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}

	return tmp.Name(), nil
}

func upload(ctx context.Context, targetURL string, body io.Reader, size int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, targetURL, body)
	if err != nil {
		return err
	}

	req.ContentLength = size
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("upload failed")
	}

	return nil
}
