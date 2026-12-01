package transcriber

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/ardanlabs/kronk/sdk/bucky"
	"github.com/ardanlabs/kronk/sdk/bucky/model"
	buckylibs "github.com/ardanlabs/kronk/sdk/tools/bucky/libs"

	"github.com/justyura/vox/04_transcriberService/internal/transcript"
)

// Whisper 通过 bucky（purego 调用 whisper.cpp 动态库）做本地转写，不需要 cgo。
type Whisper struct {
	b *bucky.Bucky
}

// New 下载（首次）并加载 whisper.cpp 动态库，然后加载模型。
func New(modelPath string) (*Whisper, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	// 1. 找到或下载适合本机的 libwhisper（Mac 上是 Metal 版，缓存在 ~/.kronk）
	lib, err := buckylibs.New(
		buckylibs.WithDetect(ctx, bucky.FmtLogger),
		buckylibs.WithValidation(true),
	)
	if err != nil {
		return nil, fmt.Errorf("bucky libs: %w", err)
	}
	if _, err := lib.Download(ctx, bucky.FmtLogger); err != nil {
		return nil, fmt.Errorf("bucky download libs: %w", err)
	}

	// 2. 加载动态库（进程内只需要一次）
	if err := bucky.Init(bucky.WithLibPath(lib.LibsPath())); err != nil {
		return nil, fmt.Errorf("bucky init: %w", err)
	}

	// 3. 加载模型
	b, err := bucky.New(
		model.WithModelPath(modelPath),
		model.WithUseGPU(true),
		model.WithLog(bucky.FmtLogger),
	)
	if err != nil {
		return nil, fmt.Errorf("bucky load model: %w", err)
	}

	return &Whisper{b: b}, nil
}

// Close 释放模型。
func (w *Whisper) Close(ctx context.Context) error {
	return w.b.Unload(ctx)
}

// Transcribe 转写一个音频文件。language 为空或 "auto" 时由 whisper 自动检测。
func (w *Whisper) Transcribe(ctx context.Context, wavePath string, language string) (transcript.Result, error) {
	f, err := os.Open(wavePath)
	if err != nil {
		return transcript.Result{}, fmt.Errorf("open audio: %w", err)
	}
	defer f.Close()

	opts := []model.TranscribeOption{
		model.WithBeamSize(5),
	}
	if language != "" && language != "auto" {
		opts = append(opts, model.WithLanguage(language))
	}

	tr, err := w.b.TranscribeFile(ctx, f, opts...)
	if err != nil {
		return transcript.Result{}, fmt.Errorf("transcribe: %w", err)
	}

	res := transcript.Result{
		Text:     strings.TrimSpace(tr.Text),
		Segments: make([]transcript.Segment, 0, len(tr.Segments)),
	}
	for _, s := range tr.Segments {
		text := strings.TrimSpace(s.Text)
		if text == "" {
			continue
		}
		res.Segments = append(res.Segments, transcript.Segment{
			StartMS: s.StartMs,
			EndMS:   s.EndMs,
			Text:    text,
		})
	}
	return res, nil
}
