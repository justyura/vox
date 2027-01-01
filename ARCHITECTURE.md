# Vox 架构｜一段 10 分钟录音如何变成文字

**用户只提交一个任务。** 03 记录进度，06 处理音频，04 转写。02 管文件和读写权限。想知道谁在做什么，先看 03 发出的消息里 `job_id` 指向哪条记录。

[▶ 跟着录音看服务通信（交互动图）](docs/architecture/vox-flow.html)　下载 HTML 后用浏览器打开，可离线播放。先看「整段转写」，再切换到「切片并行」。蓝色圆点传消息，橙色文件传内容，灰色虚线表示尚未接通。

**先选目的，再看调用。** 点击动画顶部的分组，画面会暂停在该组第一步。第二行和下拉菜单只列出本组步骤。勾选「循环本组」再播放，就能反复看这一段。

| 业务阶段 | 整段转写的步骤 | 这一阶段要拿到什么？ |
|---|---|---|
| 用户提交 | 上传文件（01–04）→ 创建任务（05–08） | 先拿到文件 ID，再拿到任务 ID。 |
| 后台异步计算 | 音频转码（09–12）→ 语音转写（13–18） | 把原始录音转成 WAV，再生成带时间戳的 JSON。13–14 是调度，15–18 是执行。 |
| 用户获取 | 获取结果（19–21）→ 生词提取（22，可选） | 下载完整转写稿；需要时再单独提取生词。 |

「切片并行」从转码派发开始：转码与切片（01–06）→ 并行转写（07–11）→ 收齐结果（12–16）→ 合并交付（17–21）。

默认的「函数大图」只显示当前参与通信的服务。每个函数都放在所属服务里，下方是文件名和行号。用 ← / → 逐段查看，切换到「服务全景」可在同一进度查看完整路径。展开「本步函数与源码位置」会暂停播放，并列出相对仓库根目录的完整路径。

例如，选择「切片并行」第 16 步，依次查看 04 如何上报、03 如何向 02 确认文件，以及 `UpdateSegmentStatus` 如何推进父任务。动画是按代码绘制的示意，不是运行时追踪。

| 想弄清楚什么 | 从哪看起 |
|---|---|
| 谁安排工作，音频经过谁？ | [服务分工](#services) |
| 现在上传一段录音会发生什么？ | [整段转写](#whole) |
| 谁决定切片，切完归谁管？ | [切片转写](#parts) |
| 为什么第 3 片完成了，用户还拿不到结果？ | [任务 ID、文件 ID 和状态](#state) |
| 怎么找到实现，验证自己的理解？ | [代码和测试](#code) |

**当前进度**　普通请求仍走整段转写。03 可以派发合并消息，04 的独立合并进程可以从 `merge` 队列接单、上传整份 JSON 并上报结果。下发切片间隔、自动派发转写和自动派发合并还没有接通。

<a id="services"></a>

## 1. 服务分工

![服务关系图。03 通过 RabbitMQ 派发任务，06 和 04 向 03 上报。客户端和 Worker 直接读写对象存储。](docs/architecture/services.svg)

| 服务 | 它回答的问题 | 主要职责 |
|---|---|---|
| [01 API](01_apiService/cmd/main.go#L58) | 谁发来的请求？ | 验证身份，将文件请求交给 02、任务请求交给 03。 |
| [02 文件服务](02_fileService/internal/service/service.go) | 文件属于谁，怎样读写？ | 保存文件记录，签发临时读写地址，向存储核实文件是否存在及其大小。 |
| [03 任务服务](03_taskService/internal/service/task.go) | 现在轮到谁，工作做到哪了？ | 在 PostgreSQL 保存任务和切片状态，向 RabbitMQ 发布消息，通过 gRPC 接收上报。 |
| [06 转码 Worker](06_transcodeService/internal/worker/worker.go#L47) | 录音如何交给转写引擎？ | 用 FFmpeg 提取音频，转成 16 kHz 单声道 WAV。启用切片时寻找切点并切开。 |
| [04 转写 Worker](04_transcriberService/internal/worker/worker.go#L43) | 这份 WAV 说了什么？ | 下载一份 WAV，调用本地 Whisper 或云端转写服务，上传含文本和时间戳的 [JSON](04_transcriberService/internal/transcript/result.go)。 |
| [04 合并 Worker](04_transcriberService/cmd/merge/main.go#L59) | 所有切片转写完后，谁生成整份稿子？ | 从 `merge` 领取一条父任务消息，合并多份 JSON，上传并上报结果。 |
| [05 生词服务](05_vocabularyService/cmd/main.go#L265) | 这段文字里有哪些生词？ | 独立处理文本。[Nginx](deploy/nginx.conf#L11) 将 `/vocab/` 转给 05，转写任务无需经过它。 |

### 为什么 03 里也有 `Download`？

03 手上有文件 ID。它调用 [02 的 Download 接口](03_taskService/internal/fileclient/grpc.go#L20)，拿到一个限时有效的下载地址。03 将地址放入 [RabbitMQ 消息](03_taskService/internal/distributor/rabbitmq.go#L21)，由接单的 Worker 直接下载文件。

- **任务消息**带 `job_id`、`input_url`、`output_url` 和 `language`。03 决定投到哪个队列，RabbitMQ 把消息交给该队列的消费者。
- **文件内容**由客户端或 Worker 与对象存储直接传输。上传用 `PUT`，下载用 `GET`。原文件、WAV 和结果 JSON 都存在对象存储里。
- **进度上报**由 Worker 通过 gRPC 发回 03。RabbitMQ 的 `Ack` 只确认一条消息已被消费，用户看到的任务状态由 03 保存。

<a id="whole"></a>

## 2. 整段转写｜当前默认流程

假设用户上传一段 10 分钟的录音。用 `T` 代表 03 返回的任务 ID。从转码到转写，两个 Worker 收到的 `job_id` 都是 `T`，处理的文件却不同。

![整段转写时序图。从上到下依次为上传原文件、派发转码、派发转写、查询并下载结果。](docs/architecture/whole-audio.svg)

| 步骤 | 03 交给谁 | 读取什么 | 写出什么 | 03 收到完成上报后做什么 |
|---|---|---|---|---|
| 转码 | 06 | 原始音视频 | 整段 WAV | 请 02 确认 WAV，选择转写队列，准备结果文件地址。 |
| 转写 | 04 | 整段 WAV | 一份 JSON | 请 02 确认 JSON，标记 `T` 为 `completed`，记录结束时间。 |

**任务 ID 一直是 `T`，结果文件 ID 会换一次。** 转码阶段，`tasks.result_file_id` 指向 WAV。03 [切换到转写阶段](03_taskService/internal/meta/postgres.go#L62) 时，把 WAV 的 ID 存入 `transcoded_file_id`，再把 `result_file_id` 改成即将写入的 JSON 文件 ID。接口把这个字段叫作 `output_file_id`。

客户端通过 [01 的 HTTP 接口](docs/API.md) 完成三步。

1. 申请上传地址，直传原始录音并确认。用原文件 ID 调用 `POST /api/v1/tasks`，拿到 `T`。
2. 用 `GET /api/v1/tasks/{task_id}` 查询 `T`。看到 `completed` 再取 `output_file_id`，避免把中间的 WAV 当作最终结果。
3. 用这个文件 ID 调用 `GET /api/v1/download/{file_id}`，从返回的地址下载 JSON。

### 长短队列和音频切片是两个决定

| 选择 | 谁来做 | 依据 | 影响 |
|---|---|---|---|
| 整段 WAV 发给哪个 Worker 池？ | 03 | `SHORT_AUDIO_SECONDS` | 只发一条转写消息，选 `transcribe-short` 或 `transcribe-long`。 |
| 一份 WAV 要不要切，在哪里切？ | 06 | 消息中的 `segment_seconds`、实际时长、静音位置 | 可能生成多份 WAV 和多条转写消息。 |

[03 按 WAV 大小估算秒数](03_taskService/internal/service/task.go#L94)，计算方式是 `字节数 / 32000` 取整数。小于或等于阈值走短队列，否则走长队列。[Compose 默认阈值为 0](docker-compose.yml#L175)，因此示例录音交给长队列的本地 Whisper。单独运行 03 时，若环境变量缺失或解析失败，[代码回退值为 600](03_taskService/cmd/main.go#L65)。选择短队列时需有对应消费者。

**加 Worker 能解决什么？** 多个用户各提交一条任务，多个 Worker 可以同时处理不同录音。单个用户只提交一条整段任务时，仍由一个转写 Worker 处理。把同一段录音拆成多条消息，才有机会让多个 Worker 分担这一次转写。

<a id="parts"></a>

## 3. 切片转写｜用同一段录音走一遍

下面用 `T` 表示父任务，`S1` 到 `S5` 表示 5 个切片的子任务 ID。实际 ID 是 UUID。**虚线框标出当前流程的断点**，实线部分可以通过测试单独验证。

![切片转写流程。06 切出五份 WAV，03 登记并派发。第 3 片先完成，等全部 5 片都完成后，父任务进入等待合并阶段。下发间隔、自动派发和最终合并尚未接通。](docs/architecture/segmented-audio.svg)

### 06 怎么选切点？

假设 03 指定目标间隔为 120 秒。06 在转码后读出实际时长，如果只有 90 秒，就直接上传整段。对于 600 秒的录音，06 依次在第 120、240、360、480 秒附近找切点。每次都从原音频起点计算，前一次切点提前不会让后续切点跟着提前。

- **第 120 秒附近有停顿。** 06 在前后各 10 秒内找至少 300 毫秒的静音，检测阈值为 −35 dB，选离目标最近的静音中点。假设选中 117.6 秒，第 1 片到这里结束，第 2 片从这里开始。
- **第 240 秒附近一直有人说话。** 06 仍在目标位置切分，前一片延长到 242 秒，后一片提前到 238 秒开始。两片都能听到这 4 秒，合并时需要处理重复文字。

### 切完交给谁？

1. **06 报清单，03 建子任务。** `PrepareSegments` 接收编号和相对原录音的起止毫秒数。03 保存每片的 ID，向 02 申请上传地址。相同清单重试时复用 ID，切点发生变化时拒绝覆盖。
2. **06 上传，03 核实。** 06 把 5 份 WAV 逐片直传到对象存储，然后用 `T` 调用 `CompleteSegments`。03 按数据库清单向 02 确认每片都存在且非空。只要缺一片，父任务就留在转码阶段。
3. **03 逐片派发。** `DispatchSegments` 按编号取待派发的切片，为每片准备独立的 WAV 下载地址和 JSON 上传地址，把 `S1` 到 `S5` 分别作为 `job_id` 发往 `transcribe-long`。03 按顺序发消息，多个 04 可以同时处理，完成顺序不受发送顺序限制。
4. **04 按切片 ID 上报。** 如果 `S3` 最先完成，04 将 `S3` 放在 `UpdateStatus.task_id` 里。03 查到这片对应的结果文件，向 02 确认文件非空，只把 `S3` 标记为 `completed`。

### 03 怎么知道结果收齐了？

假设按 `S5 → S1 → S3 → S4 → S3` 的顺序收到 5 次完成上报。`S3` 重复了，`S2` 还没完成，父任务继续等。等 `S2` 完成，03 查到 `T` 名下每一片都是 `completed`，才把 `T` 切换到 `merge / pending`。

如果最后两片同时上报，03 会先向 02 确认各自的结果文件，再在数据库事务里锁住同一条父任务记录。后一个事务能看到前一个事务提交的结果。其他录音的切片可以独立上报。

### 03 怎么把 5 份结果交给合并 Worker？

显式调用 [DispatchMerge](03_taskService/internal/service/merge.go#L25) 时，03 锁定父任务 `T`，核对全部切片都已完成，按编号读取原始切点和每片的 JSON 文件 ID。它向 02 申请 5 个下载地址，再刷新 1 个上传地址。切片路径没有上传整段 WAV，所以最终 JSON 可复用创建任务时预留的输出文件 ID。

03 将这些地址和切片时间范围打包为 [一条合并消息](docs/API.md#rabbitmq-消息格式)，发到 `merge` 队列。发送成功并提交后，`T` 进入 `merge / dispatched`。并发重试会等待同一条父任务记录解锁，发现已经派发后直接返回，不再签发地址或发送消息。

### 04 怎样生成整份转写稿？

Compose 中的 `merge` 服务运行 [04 的独立消费者](04_transcriberService/cmd/merge/main.go#L59)。它订阅 03 声明的 `merge` 队列，一次领取一条消息，解析为 `MergeMessage` 后交给 `MergeWorker.Handle`。

[Merge Worker](04_transcriberService/internal/worker/merge_worker.go#L37) 接收的 `job_id` 是父任务 `T`。消息里有每片的编号、起止毫秒数、JSON 下载地址，以及最终文件的上传地址。它只下载各片的 JSON，不下载 WAV，也不需要加载 Whisper。

Worker 先上报 `processing`，再下载各片、调用 `Merge`，最后上传整份 JSON。只有上传成功才上报 `completed`。下载、解析或合并失败时不上传残缺的结果，上传失败也会报 `failed`。测试用本地 HTTP 服务模拟对象存储，用模拟的 03 客户端记录上报。

`Merge` 先按切片编号排序，再把片内时间换算到原录音上。例如第 3 片从第 238 秒开始，片内第 7 秒的一句话会放回原录音第 245 秒。

相邻切片有重叠时，04 用时间交并比（IoU）衡量两句字幕的重合程度。比如同一句 `Yes.` 分别落在 119～120 秒和 119.12～119.92 秒，交集为 800 毫秒，并集为 1000 毫秒，IoU 为 80%。

两句文字完全相同、IoU 至少为 60%，且后一片的首句与全文开头一致时，保留前一片的字幕和时间戳，去掉后一片的重复句。60% 是初始阈值，仍需用真实录音验证。

### 03 什么时候结束父任务？

合并 Worker 用父任务 ID `T` 上报 `merge / processing`。收到 `completed` 后，03 只向 02 确认 `T` 的最终 JSON，不会再次确认 5 个切片。文件存在且大小大于 0，才写入 `completed` 和 `finished_at`。如果 Worker 上报 `failed`，03 不确认文件，直接将 `T` 标为失败并记录结束时间。

[合并上报](03_taskService/internal/meta/merge.go#L24)和派发锁住同一条父任务记录。这样 04 即使马上回报，也会等派发事务提交。若两个完成上报同时到达，后一个在锁释放后读到终态，直接返回。确认文件期间会持有该行锁。

### 还差哪几步才能交付一份完整转写稿？

- **下发切片间隔。** [03 的消息结构](03_taskService/internal/distributor/rabbitmq.go#L21) 还未包含 `segment_seconds`。[06](06_transcodeService/internal/worker/worker.go#L78) 收到的默认值是 0，所以普通请求不会触发切片。
- **自动触发派发。** `CompleteSegments` 成功后，父任务变为 `transcribe-long / pending`。目前测试显式调用 `DispatchSegments`，正常入口还没接上这一步。
- **自动触发合并。** 最后一片完成后，03 还没有自动调用 `DispatchMerge`。目前需要显式触发派发，04 才有消息可消费。

共用一个 `transcribe` 队列、混合使用 CPU、GPU 和付费 API 是后续设想。当前代码仍区分长短队列。能否混用取决于该队列中的每条消息是否都允许交给任意消费者，例如有些录音可能要求仅在本地处理。

<a id="state"></a>

## 4. 任务 ID、文件 ID 和状态

### 查进度用哪个 ID？

| 要查什么 | 去哪里查 | 例子 |
|---|---|---|
| 用户提交的整份任务 | 03 的 [`tasks`](03_taskService/internal/migrations/00001_create_tasks.sql) | `id = T`。`stage` 表示当前阶段，`status` 表示该阶段的进度。 |
| 每片的转写进度 | 03 的 [`task_segments`](03_taskService/internal/migrations/00005_create_task_segments.sql) | `task_id = T` 找到全部子任务。`id = S3` 找到第 3 片，`segment_index = 2`，编号从 0 开始。 |
| 每片读写的文件 | `task_segments` 的 [`input_file_id`](03_taskService/internal/migrations/00006_segment_input_file.sql) 和 [`result_file_id`](03_taskService/internal/migrations/00007_segment_result_file.sql) | 前者对应 WAV，后者对应 JSON。03 预分配 ID，申请地址时由 02 登记。 |
| 文件归属和上传状态 | 02 的 [`files`](02_fileService/internal/migrations/00001_create_files_table.sql) | 用 `file_id` 查 `owner`、大小和状态。文件内容保存在对象存储。 |
| 父任务各阶段耗时 | 03 的 [`task_stage_timings`](03_taskService/internal/migrations/00004_create_task_stage_timings.sql) | 每个 `(task_id, stage)` 一行，记录派发、开始、完成时间。这里没有每片的耗时。 |

03 库内，`task_segments.task_id` 和 `task_stage_timings.task_id` 都引用 `tasks.id`。跨服务用文件 ID 关联，03 通过 02 的 gRPC 接口访问文件信息。`(task_id, segment_index)` 的唯一约束保证同一父任务不会登记两次第 3 片。

### 什么时候算完成？

| 对象 | 正常路径 | 收到 `completed` 的含义 |
|---|---|---|
| 整段任务 `T` | `transcode` → `transcribe-long` 或 `transcribe-short` | 转码完成后进入转写，转写完成并确认结果后才结束任务。 |
| 切片父任务 `T` | `transcode / processing` → `transcribe-long / pending` → `merge / pending` → `merge / dispatched` → `merge / processing` → `merge / completed` | 只有整份 JSON 经 02 确认非空，03 才将父任务标记为完成。 |
| 切片 `S3` | `pending` → `dispatched` → `processing` → `completed` 或 `failed` | 这片的 JSON 已由 02 确认为非空。允许从 `dispatched` 直接上报完成。确认失败时保持原状态，可再次上报。 |

`stage` 表示正在做哪一步，`status` 表示这一步的进度。[任务状态](03_taskService/internal/model/task.go#L9)实际使用 5 种，另有一个预留值 `retring`。**`merge / pending` 表示 5 份结果已收齐，整份转写稿尚未生成。** 父任务的 `finished_at` 仍为空。

### 中途出错，哪些工作可以重试？

| 场景 | 现在的行为 |
|---|---|
| 06 没收到上传地址 | 重发相同切片清单，复用原文件 ID，为仍待上传的文件重新签名。 |
| 第 4 条消息发送明确失败 | 前 3 片的进度已经分别提交。再次调用派发时从第 4 片继续，复用结果文件 ID。 |
| 04 上报完成，但 02 查不到结果或文件为空 | 03 拒绝完成。补好文件后可再次上报。切片已经完成时，迟到的上报不会改回旧状态。 |
| 04 明确上报 `failed` | 03 将该片标为 `failed`，不确认结果文件。失败切片的重新调度和父任务处置尚未接通。 |
| 合并地址签发失败或发送明确失败 | 父任务仍为 `merge / pending`，可再次调用 `DispatchMerge`，复用同一个最终文件 ID。 |
| 04 上报合并完成，但最终 JSON 缺失或为空 | 03 返回 `FAILED_PRECONDITION`，保留原状态，补传后可重新上报。成功或失败后，迟到的合并上报不再改变结果。 |

[▶ ACK 策略对照动图](docs/architecture/ack-flow.html)　先看「完成上报未送达」第 6 步：03 都显示 `processing`，但两边的 `Ready` 数量已经不同。再切换到「ACK 前宕机」，看为什么两种手动确认策略都能重投。

**确认消费与任务完成是两件事。** 合并消费者收到 03 对 `completed` 或 `failed` 的成功回复后才 ACK。无法解码或没有有效任务 ID 的消息会被拒绝，不重新入队。上报未获确认时，消费者关闭通道，5 秒后重连；进程中断也会使未确认的消息重新入队。重新投递可能导致重复执行合并，并不保证只执行一次。

**重试边界**　当前 [发布端](03_taskService/internal/distributor/rabbitmq.go#L77) 没有等待 RabbitMQ 的发布确认，发送和 PostgreSQL 提交也不是原子操作。消息已送达而状态还没写入时，重试可能重复发送。[04 转写消费者](04_transcriberService/cmd/main.go#L105) 和 [06 转码消费者](06_transcodeService/cmd/main.go#L94) 在处理返回错误后仍会确认消费，不能依赖队列自动重投来补齐上报。

<a id="code"></a>

## 5. 代码和测试

想复习一段逻辑，可以先读右侧的测试看预期结果，再看左侧的实现。想知道父任务何时进入等待合并阶段，先看“最后一片完成”这一行。

| 想理解的行为 | 实现入口 | 对应测试 |
|---|---|---|
| 用户上传，最终下载同一份内容 | [01 文件接口](01_apiService/internal/handler/file.go) · [02 确认上传](02_fileService/internal/service/service.go#L54) | [TestUploadAndDownload](e2e/file_test.go#L64) |
| 一次整段转写如何走完 | [CreateTask](03_taskService/internal/service/task.go#L27) · [ReportStage](03_taskService/internal/service/task.go#L71) | [TestTranscriptionCompletes](e2e/task_test.go#L16) · [阶段耗时](03_taskService/internal/service/task_timing_test.go#L14) |
| 定位静音、保留上下文 | [FindSplitPoints](06_transcodeService/internal/normalizer/split_points.go#L24) · [SplitAt](06_transcodeService/internal/normalizer/split_at.go#L21) | [寻找切点](06_transcodeService/internal/normalizer/split_points_test.go#L10) · [切片内容](06_transcodeService/internal/normalizer/split_at_test.go#L10) |
| 重试复用切片和文件 ID | [PrepareSegments](03_taskService/internal/service/segments.go#L14) · [02 重新签名](02_fileService/internal/service/service.go#L44) | [清单重试](03_taskService/internal/meta/prepare_segments_integration_test.go#L27) · [并发创建](03_taskService/internal/meta/segments_integration_test.go#L44) |
| 确认所有 WAV 后进入转写 | [06 上传](06_transcodeService/internal/worker/worker.go#L90) · [CompleteSegments](03_taskService/internal/service/segments.go#L85) | [上传失败](06_transcodeService/internal/worker/segments_test.go#L124) · [缺片和补传](03_taskService/internal/meta/complete_segments_integration_test.go#L21) |
| 第 4 片派发失败后继续 | [DispatchSegments](03_taskService/internal/service/dispatch.go#L12) · [逐片提交](03_taskService/internal/meta/dispatch.go#L17) | [TestDispatchSegments_Retry](03_taskService/internal/meta/dispatch_segments_integration_test.go#L20) |
| 第 3 片最先完成 | [04 上报](04_transcriberService/internal/reporter/reporter.go#L22) · [03 接收](03_taskService/internal/service/segments.go#L58) · [查库和写状态](03_taskService/internal/meta/segments.go#L116) | [第 3 片先完成](03_taskService/internal/meta/report_segment_integration_test.go#L22) · [重试](03_taskService/internal/meta/report_segment_integration_test.go#L73) · [失败](03_taskService/internal/meta/report_segment_integration_test.go#L142) |
| 最后一片完成 | [UpdateSegmentStatus](03_taskService/internal/meta/segments.go#L127) | [乱序与重复上报](03_taskService/internal/meta/merge_ready_integration_test.go#L16) · [最后两片同时完成](03_taskService/internal/meta/merge_ready_integration_test.go#L82) |
| 5 份结果只派发 1 条合并消息 | [DispatchMerge](03_taskService/internal/service/merge.go#L25) · [锁定父任务](03_taskService/internal/meta/dispatch.go#L62) · [Publish](03_taskService/internal/distributor/rabbitmq.go#L77) | [消息内容和重复派发](03_taskService/internal/meta/dispatch_merge_integration_test.go#L22) · [失败后并发重试](03_taskService/internal/meta/dispatch_merge_integration_test.go#L112) |
| 合并各片转写结果 | [Merge](04_transcriberService/internal/transcript/merge.go#L18) · [时间交并比](04_transcriberService/internal/transcript/merge.go#L61) | [顺序和时间戳](04_transcriberService/internal/transcript/merge_test.go#L9) · [重叠处重复识别](04_transcriberService/internal/transcript/merge_test.go#L55) · [时间戳偏差](04_transcriberService/internal/transcript/merge_test.go#L92) |
| 从 `merge` 队列接单和确认消费 | [consume](04_transcriberService/cmd/merge/main.go#L59) · [handleDelivery](04_transcriberService/cmd/merge/main.go#L88) | [坏消息、正常完成和进程中断](04_transcriberService/internal/worker/merge_consumer_integration_test.go#L26) · [失败上报与 ACK](04_transcriberService/cmd/merge/main_test.go#L14) |
| 下载各片 JSON、上传整份转写稿后再上报 | [MergeWorker.Handle](04_transcriberService/internal/worker/merge_worker.go#L37) · [合并与上传](04_transcriberService/internal/worker/merge_worker.go#L53) | [正常合并](04_transcriberService/internal/worker/merge_worker_test.go#L22) · [失败处理](04_transcriberService/internal/worker/merge_worker_test.go#L44) · [静音片](04_transcriberService/internal/worker/merge_worker_test.go#L71) |
| 确认最终文件并结束父任务 | [UpdateStatus](03_taskService/internal/grpcserver/grpc.go#L83) · [UpdateMergeStatus](03_taskService/internal/meta/merge.go#L24) · [确认最终 JSON](03_taskService/internal/service/merge.go#L59) | [TestReportMerge](03_taskService/internal/meta/report_merge_integration_test.go#L20) |

### 只跑一次派发和上报测试

在仓库根目录运行。GoLand 中选择同一个包，在 Go tool arguments 填 `-tags=integration`。

```bash
go test -tags=integration -count=1 -v -run '^(TestDispatchSegments_Retry|TestReportSegment_.*|TestDispatchMerge.*|TestReportMerge)$' ./03_taskService/internal/meta
```

测试使用真实 PostgreSQL。未设置 `TEST_DATABASE_URL` 时会通过 Docker 启动临时数据库并自动清理。上报测试通过进程内 gRPC 调用 03，模拟 02 和 RabbitMQ，无需启动 Whisper。它验证了派发和记录结果的逻辑，不能据此推断切片已经端到端跑通或已经提速。

**性能对比起点**　[长音频基准](BENCHMARK_GUIDE.md) 中，单个预热后的 Whisper Worker 转写 10 分钟合成录音，3 次任务总耗时的中位数为 **42.81 秒**，转写处理耗时中位数为 **42.14 秒**。切片流程接通后，应在相同环境下测到最终合并完成，再检查切点附近有无漏字、重复和时间戳偏移。

[项目入口](README.md) · [接口说明](docs/API.md) · [性能基准](BENCHMARK_GUIDE.md) · [路线图](ROADMAP.md)
