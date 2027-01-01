# Vox

上传音频，拿到带时间戳的转写文本和一份生词表。

Go 实现，6 个服务：API、文件、任务、转码、转写、生词。音频由客户端直传对象存储，任务经 RabbitMQ 派发；长音频走本地 whisper，短音频可走 ElevenLabs。

## 功能

- 邮箱注册 / 登录，JWT 鉴权
- 预签名 URL 直传 MinIO 或阿里云 OSS
- 转码为 16 kHz 单声道 WAV
- 本地 whisper / ElevenLabs 两种转写引擎，按音频长度分流
- 结果包含全文和逐句时间戳
- 基于 ECDICT 提取生词
- 文件列表、下载、删除（级联任务和产物）
- Docker Compose 启动；提供 Kubernetes 清单

## 一键启动

前置：Docker Desktop（Compose v2）。

```bash
git clone git@github.com:justyura/vox.git
cd vox
cp .env.example .env
docker compose up -d --build
```

启动后：

- API：http://localhost:8081/api/v1
- 统一入口：http://localhost:8080（`/api`、`/vocab` 由 nginx 转发；前端需要同级目录的 `vox-web`）
- RabbitMQ：http://localhost:15672（`vox` / `vox`）
- MinIO：http://localhost:9001（`minioadmin` / `minioadmin`）

首次构建会下载 Go 依赖、whisper 模型和 ECDICT 词典；第一次转写会下载 whisper 动态库。

停止：

```bash
docker compose down
```

清空数据：

```bash
docker compose down -v
```

### 可选：云端转写

在 `.env` 里设置 `ELEVENLABS_API_KEY`，把 `SHORT_AUDIO_SECONDS` 改成 `600`，然后：

```bash
docker compose --profile cloud up -d --build
```

## 架构

[跟着一段 10 分钟录音读懂 Vox](ARCHITECTURE.md) · [整段转写时序图](docs/architecture/whole-audio.svg) · [切片并行流程图](docs/architecture/segmented-audio.svg)

![Vox 服务分工与文件传输路径](docs/architecture/services.svg)

01 提供 HTTP 接口（8081），通过 gRPC 调用 02（50051）和 03（50052）。05 单独提供 HTTP 接口（8090）。转码和转写 Worker 分别消费各自的队列，可以独立增加实例。

| 服务 | 职责 |
|---|---|
| `01_apiService` | HTTP 入口：鉴权、参数校验、gRPC 转发 |
| `02_fileService` | 文件元数据、预签名上传 / 下载、删除 |
| `03_taskService` | 任务状态机、阶段推进、队列派发 |
| `04_transcriberService` | 转写 Worker（本地 Whisper 或 ElevenLabs）和独立的合并 Worker（`merge`） |
| `05_vocabularyService` | 生词提取（ECDICT） |
| `06_transcodeService` | ffmpeg 转码 worker |

## 测试

```bash
go test ./...
```

单元测试不依赖数据库、RabbitMQ 或模型；`06` 的转码测试需要本机安装 ffmpeg 和 ffprobe。

验证独立合并消费者（需要 Docker，测试会启动并清理临时 RabbitMQ，模拟 03 和对象存储）：

```bash
go test -tags=integration -count=1 -v -run '^TestMergeConsumer$' ./04_transcriberService/internal/worker
```

Compose 中的 `merge` 服务只消费合并消息。普通转写请求还不会自动切片，详见[切片流程](ARCHITECTURE.md#parts)。

## API

注册 / 登录 → 申请上传 → 直传对象存储 → 确认上传 → 创建任务 → 轮询任务 → 下载结果。

完整接口见 [docs/API.md](docs/API.md)。

## 文档

- [CHANGELOG.md](CHANGELOG.md)
- [ROADMAP.md](ROADMAP.md)
- [docs/API.md](docs/API.md)
