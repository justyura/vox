# 03 任务服务 · 测试阅读指南

**第一次看，先读 [自动派发的三种情况](integration/dispatch_test.go#L16)。** 每个 `t.Run` 都从新任务开始，按「准备任务 → 发出通知 → 检查结果」读。`job` 代表一份录音，`job.parts` 是登记的切片，`job.queue.sent` 是 03 已发出的转写消息。

想追一份录音的处理过程，按下面四步读。只有想知道模拟文件、模拟队列或进程内 gRPC 怎么工作时，才需要打开 [setup_test.go](integration/setup_test.go)。

## 1. 登记与上传 · [segments_test.go](integration/segments_test.go)

| 测试 | 在防什么问题？ |
|---|---|
| [TestPrepareSegments_Retry](integration/segments_test.go#L15) | 06 没收到上传地址又申请一次：可以重新签名，不能重复建子任务、换文件 ID 或用新切点覆盖旧清单。 |
| [TestCompleteSegments](integration/segments_test.go#L41) | 无清单或缺一片都不能进入转写；补传后可以继续。重复通知不再向 02 确认同一批 WAV。 |

## 2. 派发转写 · [dispatch_test.go](integration/dispatch_test.go)

| 测试 | 在防什么问题？ |
|---|---|
| [TestCompleteSegments_AutoDispatch](integration/dispatch_test.go#L16) | 5 片传齐后自动发 5 条消息；缺第 5 片时一条也不发；重复通知不重发。还会核对每条消息的 ID、队列、语言和文件地址。 |
| [TestDispatchSegments_Retry](integration/dispatch_test.go#L48) | 第 4 条明确发送失败，前三片不能白做。另一个 03 实例收到重试通知后只发第 4、5 片，第 4 片复用原结果文件。 |

## 3. 上报与收齐 · [report_test.go](integration/report_test.go)

| 测试 | 在防什么问题？ |
|---|---|
| [TestReportSegment_ThirdFinishesFirst](integration/report_test.go#L16) | 第 3 片先完成，只确认它的 JSON，不动其他切片，不结束父任务。 |
| [TestReportSegment_Retry](integration/report_test.go#L39) | 缺失或空 JSON 不能算成功；补传后能完成。过期阶段、迟到或重复上报不改写进度。 |
| [TestReportSegment_Failed](integration/report_test.go#L80) | 一片失败，其余四片成功也不能开始合并。 |
| [TestReportSegment_ReadyToMerge](integration/report_test.go#L96) | `5、1、3、4、3` 是五次上报，但只有四片完成。等第 2 片到齐才进入 `merge/pending`；迟到通知不能重做已完成的工作。 |
| [TestReportSegment_ReadyToMergeConcurrent](integration/report_test.go#L129) | 最后两片同时结束时，父任务也必须进入等待合并阶段。 |

## 4. 合并与交付 · [merge_test.go](integration/merge_test.go)

| 测试 | 在防什么问题？ |
|---|---|
| [TestDispatchMerge](integration/merge_test.go#L19) | 缺片不签地址、不派发；收齐后只发一条合并消息，使用父任务 ID、实际切点、每片 JSON 地址和整份结果的上传地址。 |
| [TestDispatchMerge_Retry](integration/merge_test.go#L57) | 签名或发送失败不能丢掉待合并的任务；两个 03 实例同时重试只发一条消息。 |
| [TestReportMerge](integration/merge_test.go#L91) | 未派发不能上报；最终文件缺失或为空不能成功；合并失败不确认文件；重复、迟到或并发上报不会重复确认或改写终态。 |

**测试边界：** 这里运行真实 03 逻辑和 PostgreSQL，模拟 02 和 RabbitMQ，不启动 04、06，也不进行实际转写。06 的上传完成通知会自动触发切片派发。收齐 JSON 后仍需显式调用 `DispatchMerge`，这些测试不代表普通请求已经能自动切片并交付结果。

## 数据库层只查什么？

[internal/meta/segments_integration_test.go](internal/meta/segments_integration_test.go) 直接写入并查询 PostgreSQL，不经过 gRPC 或消息队列。

- [TestPostgres_CreateSegmentsIdempotent](internal/meta/segments_integration_test.go#L18)：重复插入同一份五片清单，数量、编号、时间范围和子任务 ID 不变。
- [TestPostgres_CreateSegmentsConcurrent](internal/meta/segments_integration_test.go#L32)：十个请求同时插入同一份清单，最终只有五行，内容正确。

<details>
<summary>其他 03 单元测试：整段转写、接口、计时和删除（不需要 Docker）</summary>

| 测试 | 期望行为 |
|---|---|
| [TestShortAudio](internal/service/task_test.go#L17) | 60 秒录音从转码进入短队列，最终完成。 |
| [TestLongAudio](internal/service/task_test.go#L67) | 600 秒录音整段转写时走长队列。 |
| [TestReportStage_LateProcessing](internal/service/task_test.go#L93) | 已完成后收到迟到的 processing 不回退。 |
| [TestReportStage_LateTranscodeCompletion](internal/service/task_test.go#L113) | 迟到的转码完成通知不能结束正在转写的任务。 |
| [TestCreateTask_QueueDown](internal/service/task_test.go#L154) | 创建时发不出转码消息，任务标为失败。 |
| [TestCreateTask_FastWorker](internal/service/task_test.go#L173) | 极快的 Worker 刚接单就上报失败，不能被后写入的派发状态覆盖。 |
| [TestReportStage_QueueDown](internal/service/task_test.go#L191) | 整段转码完成后派发转写失败，父任务标为失败。 |
| [TestDeleteByInput_TaskRunning](internal/service/task_test.go#L212) | 仍有活动任务时不删除任何关联数据。 |
| [TestDeleteByInput_TaskDone](internal/service/task_test.go#L240) | 结束后删除关联的转码文件、转写稿和任务记录。 |
| [TestTaskStageDurations](internal/service/task_timing_test.go#L14) | 记录两阶段的六个时间点，区分排队耗时与处理耗时。 |
| [TestGetTask_NotFound](internal/grpcserver/grpc_test.go#L21) | 查询不存在的任务得到 `NotFound`。 |
| [TestCreateTask_FileNotFound](internal/grpcserver/grpc_test.go#L35) | 输入文件不存在时向 01 传回 `NotFound`。 |
| [TestCreateTask_UnknownType](internal/grpcserver/grpc_test.go#L53) | 拒绝未知任务类型。 |
| [TestInvalidID](internal/grpcserver/grpc_test.go#L71) | 非法 ID 返回 `InvalidArgument`。 |
| [TestUpdateStatus_MissingStage](internal/grpcserver/grpc_test.go#L91) | 上报缺少阶段时直接拒绝。 |
| [TestDeleteTasksByInput_TaskRunning](internal/grpcserver/grpc_test.go#L105) | 删除仍在处理的任务返回 `FailedPrecondition`。 |
| [TestDelete_AlreadyGone](internal/fileclient/grpc_test.go#L17) | 重试删除时文件已不存在，视为已删。 |
| [TestDelete_FileServiceDown](internal/fileclient/grpc_test.go#L31) | 02 不可用时必须返回错误，不能假装删除成功。 |

</details>

## 怎么跑？

在仓库根目录执行。集成测试默认通过 Docker 启动和清理临时 PostgreSQL。若设置 `TEST_DATABASE_URL`，会改用指定数据库中的隔离 schema；只应指向测试库。

```bash
# 先跑一个场景组
go test -tags=integration -count=1 -v -run '^TestCompleteSegments_AutoDispatch$' ./03_taskService/integration

# 跑四个业务阶段
go test -tags=integration -count=1 ./03_taskService/integration

# 单独跑数据库约束测试
go test -tags=integration -count=1 ./03_taskService/internal/meta

# 03 全部测试，含竞态检测
go test -race -tags=integration -count=1 ./03_taskService/...
```

GoLand：在测试旁点运行，配置的 **Go tool arguments** 填 `-tags=integration`。原来指向 `internal/meta` 的业务测试请改用 `03_taskService/integration`。不加这个标签时，`go test ./03_taskService/...` 只运行普通测试。
