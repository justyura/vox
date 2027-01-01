# Vox API 文档

Vox 是一个音频转写（语音 → 文字）服务，由 6 个独立服务组成。对外只暴露 `01_apiService` 和 `05_vocabularyService` 的 HTTP 接口，其余服务通过 gRPC / RabbitMQ 在内部协作。

```
Client ──HTTP──▶ 01_apiService :8081 ──gRPC──▶ 02_fileService  :50051（文件元数据 + 对象存储预签名）
   │                  │
   │                  └──gRPC──▶ 03_taskService  :50052（任务状态机）
   │                                 │
   │                                 └──RabbitMQ exchange vox.tasks──▶ 06_transcodeService    队列 transcode
   │                                                                   04_transcriberService  队列 transcribe-short
   │                                                                                         队列 transcribe-long
   │
   └──HTTP──▶ 05_vocabularyService :8090（/vocab/ 由 nginx 反向代理）
```

- 默认入口（docker-compose + nginx）：`http://localhost:8080`
  - `/api/...` → `api:8081`（路径原样透传）
  - `/vocab/...` → `vocab:8090/`（去掉 `/vocab` 前缀）
- 直接访问 API 服务：`http://localhost:8081`
- 所有 ID（user_id、file_id、task_id）均为 UUID 字符串。

---

## 1. 通用约定

### 1.1 请求与响应格式

- 除 `POST /vocab/v1/extract` 和 `POST /tasks` 使用 JSON 外，其余 POST 接口使用 `application/x-www-form-urlencoded` 或 `multipart/form-data` 表单字段。
- 成功响应为 JSON（部分接口无响应体，见各接口说明）。
- 失败响应统一为：

```json
{ "error": "错误信息" }
```

### 1.2 认证

除 `/api/v1/signup` 和 `/api/v1/login` 外，所有 `/api/v1/*` 接口都需要携带 JWT：

```
Authorization: Bearer <token>
```

Token 由 signup / login 返回，HS256 签名，有效期 24 小时，payload 包含 `userid`、`email`、`exp`。缺失、格式错误或过期时返回：

```
HTTP 401
{ "error": "invalid token" }
```

---

## 2. 公开 HTTP API（01_apiService）

Base URL：`/{前缀}/api/v1`（直接访问为 `http://localhost:8081/api/v1`，经 nginx 为 `http://localhost:8080/api/v1`）

### 2.1 用户

#### POST /api/v1/signup — 注册

表单参数：

| 字段 | 类型 | 必填 | 说明 |
|---|---|---|---|
| email | string | 是 | 邮箱，唯一 |
| password | string | 是 | 密码 |

响应 `200`：

```json
{
  "message": "user created successfully",
  "token": "<jwt>"
}
```

错误：

| 状态码 | 响应 | 场景 |
|---|---|---|
| 400 | `{"error":"email and password required"}` | 缺少 email 或 password |
| 409 | `{"error":"email already registered"}` | 邮箱已注册 |
| 500 | `{"error":"internal error"}` | 内部错误 |

```bash
curl -X POST http://localhost:8081/api/v1/signup \
  -d "email=alice@example.com" -d "password=secret123"
```

#### POST /api/v1/login — 登录

表单参数：`email`、`password`（均必填）。

响应 `200`：

```json
{
  "message": "login successful",
  "token": "<jwt>"
}
```

错误：`400` 参数缺失；`401` `{"error":"invalid credentials"}`（邮箱不存在或密码错误）；`500` 内部错误。

#### GET /api/v1/whoami — 当前用户

需要认证。

响应 `200`：

```json
{
  "user_id": "6f0e...",
  "email": "alice@example.com"
}
```

---

### 2.2 文件

文件采用客户端直传对象存储（MinIO / 阿里云 OSS）的方式：先向后端申请预签名上传 URL，再由客户端自行 `PUT`，最后调用 complete 让服务端确认并记录文件大小。对象存储中的 key 即 `file_id`。

文件状态（`status`）：

| 状态 | 说明 |
|---|---|
| `pending` | 已创建记录、尚未完成上传确认 |
| `ready` | 已完成上传确认（complete 成功后） |

#### POST /api/v1/upload — 申请上传

需要认证。表单参数：

| 字段 | 类型 | 必填 | 说明 |
|---|---|---|---|
| filename | string | 是 | 原始文件名（仅用于展示） |

响应 `200`：

```json
{
  "upload_url": "http://minio:9000/vox/<file_id>?X-Amz-...",
  "file_id": "<uuid>"
}
```

- `upload_url` 为预签名 `PUT` URL，有效期由 `PRESIGN_TTL` 控制（默认 24h）。
- 客户端步骤：拿到 `upload_url` 后，用 HTTP `PUT` 把文件二进制上传到该 URL（Content-Type 任意，无额外鉴权头），然后调用 complete 接口。

错误：`400` `{"error":"filename required"}`；`500` `{"error":"upload failed"}`。

#### POST /api/v1/files/:fileid/complete — 确认上传完成

需要认证。无请求体。

服务端会检查对象存储中对应对象是否存在，若存在则将文件标记为 `ready` 并记录大小；用户只能操作自己的文件（否则视为不存在）。

响应 `200`：

```json
{ "size": 123456 }
```

错误：

| 状态码 | 响应 | 场景 |
|---|---|---|
| 400 | `{"error":"invalid file_id"}` | 文件 ID 格式不对 |
| 404 | `{"error":"file not found"}` | 文件记录不存在或不属于当前用户 |
| 409 | `{"error":"upload not completed"}` | 对象存储中还没有该对象（未 PUT 或 PUT 失败） |
| 500 | `{"error":"complete upload failed"}` | 内部错误 |

```bash
# 1) 申请上传
FILE_ID=$(curl -s -X POST http://localhost:8081/api/v1/upload \
  -H "Authorization: Bearer $TOKEN" -d "filename=sample.mp3" | jq -r .file_id)
UPLOAD_URL=$(...)   # 取响应中的 upload_url

# 2) 直接 PUT 到对象存储
curl -X PUT --data-binary @sample.mp3 "$UPLOAD_URL"

# 3) 确认
curl -X POST http://localhost:8081/api/v1/files/$FILE_ID/complete \
  -H "Authorization: Bearer $TOKEN"
```

#### GET /api/v1/download/:fileid — 获取下载链接

需要认证。返回预签名下载 URL（不会直接代理文件内容）。

响应 `200`：

```json
{ "download_url": "http://minio:9000/vox/<file_id>?X-Amz-..." }
```

错误：`400` `{"error":"invalid file_id"}`（文件 ID 格式不对）；`404` `{"error":"file not found"}`（不存在或非本人文件）；`500` `{"error":"download failed"}`。

#### GET /api/v1/listfiles — 文件列表

需要认证。返回当前用户的所有文件（不保证排序）。

响应 `200`：

```json
{
  "files": [
    {
      "file_id": "0b6c...",
      "owner": "6f0e...",
      "file_name": "sample.mp3",
      "size": 123456,
      "status": "ready",
      "created_at": "2025-01-02T03:04:05Z"
    }
  ]
}
```

字段说明：`file_id` 文件 ID；`owner` 所有者 user_id；`file_name` 文件名；`size` 字节数（未完成上传时为 0）；`status` 见上文；`created_at` RFC3339 时间。没有文件时 `files` 为空数组。

#### DELETE /api/v1/files/:fileid — 删除文件

需要认证。级联删除：先删除该文件作为输入的所有任务及其产物（转码中间文件、转写结果文件），再删除输入文件本身（对象存储对象 + 元数据记录）。

响应 `204`（无响应体）。

错误：

| 状态码 | 响应 | 场景 |
|---|---|---|
| 400 | `{"error":"invalid file_id"}` | 文件 ID 格式不对 |
| 409 | `{"error":"这个文件还有任务在处理，完成后再删除"}` | 该文件还有 `pending` / `dispatched` / `processing` 状态的任务 |
| 404 | `{"error":"file not found"}` | 文件不存在或不属于当前用户 |
| 500 | `{"error":"delete tasks failed"}` / `{"error":"delete file failed"}` | 内部错误 |

---

### 2.3 任务

#### POST /api/v1/tasks — 创建任务

需要认证。请求体为 JSON：

```json
{
  "input_file_id": "<file_id>",
  "type": "transcribe",
  "language": "en"
}
```

| 字段 | 类型 | 必填 | 说明 |
|---|---|---|---|
| input_file_id | string | 是 | 输入文件 ID（需为当前用户的文件） |
| type | string | 是 | 任务类型，目前只支持 `transcribe` |
| language | string | 否 | 识别语言；空或 `auto` 表示自动检测 |

> 注意：当前 `CreateTask` 不校验输入文件是否属于当前用户/是否存在，文件不存在会导致任务失败或出错。

响应 `200`：

```json
{ "task_id": "<uuid>" }
```

错误：`400` `{"error":"invalid request body"}`（JSON 不合法）；`400` `{"error":"input_file_id and type required"}`；`400` `{"error":"invalid input_file_id"}`（文件 ID 格式不对）；`400` `{"error":"unsupported task type"}`（`type` 不是 `transcribe`）；`404` `{"error":"file not found"}`（文件不存在或非本人文件）；`500` `{"error":"create task failed"}`（例如消息投递失败）。

创建时的行为：
1. 生成 `task_id` 和结果文件记录（`result-<task_id>`），申请输入文件下载 URL 与结果文件上传 URL。
2. 写入任务（`status=pending`，`stage` 初始化为 `type`；`type=transcribe` 时 `stage=transcode`）。
3. 标记 `status=dispatched`。先改状态再投递，避免盖掉 worker 汇报的状态。
4. 按 `stage` 作为 routing key 投递到 RabbitMQ exchange `vox.tasks`。投递失败则标记任务 `failed`。

#### GET /api/v1/tasks — 任务列表

需要认证。返回当前用户的所有任务（不保证排序）。

响应 `200`：

```json
{
  "tasks": [
    {
      "task_id": "<uuid>",
      "type": "transcribe",
      "user_id": "<uuid>",
      "input_file_id": "<uuid>",
      "output_file_id": "<uuid>",
      "status": "completed",
      "created_at": "2025-01-02T03:04:05Z",
      "finished_at": "2025-01-02T03:04:20Z",
      "stage": "transcribe-short"
    }
  ]
}
```

字段说明：

| 字段 | 说明 |
|---|---|
| task_id | 任务 ID |
| type | 用户请求的类型（`transcribe`） |
| stage | 当前阶段，可取 `transcode`、`transcribe-short`、`transcribe-long` 或 `merge`（合并各片的转写结果） |
| user_id | 所属用户 |
| input_file_id | 输入文件 ID |
| output_file_id | 当前阶段的输出文件 ID（任务完成后即为最终转写结果文件，可直接用 `/download/:fileid` 获取） |
| status | 任务状态，见下表 |
| created_at / finished_at | 创建时间 / 结束时间（仅 `completed` 或 `failed` 时有值，否则省略） |

任务状态：

| 状态 | 说明 |
|---|---|
| `pending` | 等待处理。切片父任务在 `transcribe-long` 阶段等待所有切片转写完成，在 `merge` 阶段等待合并 |
| `dispatched` | 已投递到队列，等待 worker 处理 |
| `processing` | worker 处理中 |
| `completed` | 完成 |
| `failed` | 失败 |
| `retring` | 保留状态，当前未使用 |

#### GET /api/v1/tasks/:taskid — 查询单个任务

需要认证。只能查询自己的任务，否则返回 404。

响应 `200`：`{ "task": { ...Task，字段同上 } }`

错误：`400` `{"error":"invalid task_id"}`（任务 ID 格式不对）；`404` `{"error":"task not found"}`（任务不存在或不属于当前用户）；`500` `{"error":"query task failed"}`。

---

## 3. 任务处理流程

`transcribe` 任务的完整处理链路：

```
CreateTask
  └─ stage=transcode → 队列 transcode
        └─ 06_transcodeService: ffmpeg 转为 16000Hz 单声道 WAV，上传到 output_url
              └─ 上报 completed → 03_taskService 确认产物大小
                    ├─ 按时长（size/32000 秒）路由：
                    │    ≤ SHORT_AUDIO_SECONDS（默认 600s）→ 队列 transcribe-short
                    │    > SHORT_AUDIO_SECONDS            → 队列 transcribe-long
                    └─ Advance: 保存转码文件为 transcoded_file_id，申请新的结果文件，
                               stage 切换，status=dispatched，投递转写队列
                          └─ 04_transcriberService：
                               ├─ cmd/main.go     whisper.cpp（本地，消费 transcribe-long）
                               └─ cmd/cloud/main.go ElevenLabs scribe_v2（云端，消费 transcribe-short，受 QUEUE 覆盖）
                                     └─ 下载音频 → 转写 → PUT JSON 结果到 output_url
                                           └─ 上报 completed → 任务标记 completed（记录 finished_at）
```

Worker 处理前上报 `processing`，失败上报 `failed`，成功上报 `completed`。整段转写时，当前阶段上报失败会结束任务。

[切片转写](../ARCHITECTURE.md#parts)时，04 用切片 ID 上报。单片失败会阻止合并，父任务仍为 `transcribe-long / pending`。全部切片完成后，03 将父任务切换到 `merge / pending`，此时尚未生成最终文件，`finished_at` 为空。

### 转写结果文件格式

结果文件是存储在对象存储中的 JSON（用任务返回的 `output_file_id` 调用 `GET /api/v1/download/:fileid` 获取）：

```json
{
  "text": "Hello world. This is a test.",
  "segments": [
    { "start_ms": 0, "end_ms": 1520, "text": "Hello world." },
    { "start_ms": 1600, "end_ms": 3200, "text": "This is a test." }
  ]
}
```

- `text`：完整文本
- `segments[]`：带毫秒时间戳的片段，`start_ms` / `end_ms` / `text`（whisper 与 ElevenLabs 两种实现输出结构一致）

### RabbitMQ 消息格式

Exchange `vox.tasks`（direct，持久化）绑定四个持久队列：`transcode`、`transcribe-short`、`transcribe-long`、`merge`。routing key 等于队列名。

转码和转写消息（切片转写时 `job_id` 是切片 ID）：

```json
{
  "job_id": "<task_id>",
  "input_url": "<预签名下载 URL>",
  "output_url": "<预签名上传 URL>",
  "language": "en"
}
```

合并消息（`job_id` 是父任务 ID）。`segments` 按原始编号排列，时间单位是毫秒，`result_url` 指向每片的转写 JSON，不是 WAV。下面两片在 118–122 秒重叠：

```json
{
  "job_id": "<父任务 ID>",
  "segments": [
    {"index": 0, "start_ms": 0, "end_ms": 122000, "result_url": "<第 1 片 JSON 下载地址>"},
    {"index": 1, "start_ms": 118000, "end_ms": 240000, "result_url": "<第 2 片 JSON 下载地址>"}
  ],
  "output_url": "<整份 JSON 上传地址>"
}
```

目前需显式调用 03 内部的 `DispatchMerge`。成功派发后父任务进入 `merge / dispatched`。04 的独立 `merge` 进程每次从同名队列领取一条消息。它不加载转写模型，也不使用云端 API。

合并消费者只在 03 成功接收 `completed` 或 `failed` 后发送 ACK。无法解析的 JSON 或没有有效 `job_id` 的消息直接拒绝且不重新入队。若上报出错，消费者关闭通道并在 5 秒后重连，未确认消息可重新投递。

合并 Worker 用父任务 ID 调用 `UpdateStatus`：

- `processing`：标记合并中，不确认文件。尚未派发时，任何合并上报都返回 `FAILED_PRECONDITION`。
- `completed`：03 向 02 确认父任务的最终文件。文件尚未上传或大小为 0 时返回 `FAILED_PRECONDITION`，状态不变，补传后可以重报。
- `failed`：直接结束任务，不确认文件。任务成功或失败后，重复及迟到的合并上报不再改变状态和 `finished_at`。

---

## 4. 词汇服务（05_vocabularyService）

独立 HTTP 服务，监听 `:8090`。经 nginx 访问时前缀为 `/vocab`（`/vocab/v1/extract` → `/v1/extract`）。无需认证。

启动时从 `DICT_PATH` 加载 ECDICT 词典（CSV）到内存；从文本中提取英文单词，跳过单字符词和词典中不存在的词，排除基础词（tag 含 `zk` / `gk` / `cet4`，按词形还原后的原形判断），排除词频排名（BNC/FRQ 较小值）为 0 或小于 5000 的常见词，返回"可能不会"的词。

### POST /v1/extract — 提取生词

请求体 JSON：

```json
{ "text": "The algorithm requires meticulous optimization." }
```

响应 `200`：

```json
{
  "words": [
    {
      "word": "meticulous",
      "count": 1,
      "rank": 12345,
      "translation": "a. 小心翼翼的；细致的"
    }
  ]
}
```

| 字段 | 说明 |
|---|---|
| word | 文本中出现的词形（小写） |
| count | 出现次数 |
| rank | 原形的词频排名（越小越常见） |
| translation | 文本中这个词形的中文释义（取 ECDICT 翻译的第一行） |

排序：按 `rank` 降序（越生僻越靠前），相同按 `count` 降序，再相同按字母顺序。没有匹配时返回 `{"words":[]}`。

错误：`400` 请求体不是合法 JSON（纯文本 `invalid json`）。

```bash
curl -X POST http://localhost:8080/vocab/v1/extract \
  -H 'Content-Type: application/json' \
  -d '{"text":"The algorithm requires meticulous optimization."}'
```

---

## 5. 内部 gRPC 服务

内部服务均使用明文 gRPC，并开启了 gRPC reflection（可用 grpcurl 调试）。proto 文件位于 `02_fileService/proto/file.proto`、`03_taskService/proto/task.proto`。

### 5.1 FileManager（02_fileService，:50051）

服务：`file.FileManager`

| RPC | 请求 | 响应 | 说明 |
|---|---|---|---|
| Upload | `UploadRequest{user_id, filename, segment_file_id?}` | `UploadReply{upload_url, file_id}` | 普通上传创建新文件。03 为切片指定 `segment_file_id` 时，同一用户、同一文件名的待上传文件可重新签发 PUT URL。 |
| Download | `DownloadRequest{file_id, user_id}` | `DownloadReply{download_url}` | 校验归属后返回预签名 GET URL；不存在/无权限 → `NOT_FOUND` |
| CompleteUpload | `CompleteUploadRequest{file_id, user_id}` | `CompleteUploadReply{size}` | 校验对象存在并标记 `ready`；不存在/无权限 → `NOT_FOUND`；对象未上传 → `FAILED_PRECONDITION` |
| ListFiles | `ListFilesRequest{user_id}` | `ListFilesReply{files[]FileInfo}` | `FileInfo{file_id, owner, file_name, size, status, created_at}`（created_at 为 RFC3339） |
| DeleteFile | `DeleteFileRequest{file_id, user_id}` | `DeleteFileReply{}` | 先删对象存储对象再删元数据；不存在/无权限 → `NOT_FOUND` |

### 5.2 TaskManager（03_taskService，:50052）

服务：`task.TaskManager`

| RPC | 请求 | 响应 | 说明 |
|---|---|---|---|
| CreateTask | `CreateTaskRequest{user_id, input_file_id, type, language}` | `CreateTaskResponse{task_id}` | 创建并投递任务 |
| ListTasks | `ListTasksRequest{user_id}` | `ListTasksResponse{tasks[]Task}` | 用户任务列表 |
| GetTask | `GetTaskRequest{task_id}` | `GetTaskResponse{task}` | 查询单个任务 |
| PrepareSegments | `PrepareSegmentsRequest{task_id, segments[]}` | `PrepareSegmentsResponse{segments[]}` | 仅处理转码中的任务。按顺序传入从 0 开始的 `index`、`start_ms`、`end_ms`，允许重叠，不允许留空隙。返回 `index`、`segment_id`、`file_id`、`upload_url`。重试复用 ID，切片方案变化返回 `FAILED_PRECONDITION`。 |
| CompleteSegments | `CompleteSegmentsRequest{task_id}` | `CompleteSegmentsResponse{}` | 03 按已保存的清单向 02 确认各片。没有清单或尚未上传完成返回 `FAILED_PRECONDITION`。全部确认后进入 `transcribe-long` 的 `pending` 状态，重复确认返回成功。 |
| UpdateStatus | `UpdateStatusRequest{task_id, status, stage}` | `UpdateStatusResponse{}` | Worker 必须上报 `stage`（`transcode`、`transcribe-short`、`transcribe-long` 或 `merge`）和 `status`（`completed`、`failed` 或 `processing`）。非法值返回 `INVALID_ARGUMENT`。`task_id` 填消息中的 `job_id`，转写切片时用切片 ID，合并时用父任务 ID。阶段不匹配时忽略上报。转码完成后推进阶段；全部切片完成后父任务进入 `merge / pending`。切片和合并上报完成时分别确认对应的非空 JSON。合并尚未派发时上报返回 `FAILED_PRECONDITION`。 |
| DeleteTasksByInput | `DeleteTasksByInputRequest{user_id, input_file_id}` | `DeleteTasksByInputResponse{}` | 删除某输入文件的全部任务及其产物文件；存在未结束任务 → `FAILED_PRECONDITION` |

`Task` 消息字段：`task_id`、`type`、`user_id`、`input_file_id`、`output_file_id`、`status`、`created_at`、`finished_at`、`stage`（`google.protobuf.Timestamp`）。

---

## 6. 环境变量与端口速查

### 端口

| 服务 | 端口 | 协议 |
|---|---|---|
| api（01_apiService） | 8081 | HTTP |
| file（02_fileService） | 50051 | gRPC |
| task（03_taskService） | 50052 | gRPC |
| vocab（05_vocabularyService） | 8090 | HTTP |
| minio | 9000（API）/ 9001（控制台） | HTTP |
| rabbitmq | 5672（AMQP）/ 15672（管理） | AMQP |
| userdb / filedb / taskdb | 5432 / 5433 / 5434（宿主机映射） | PostgreSQL |

### 主要环境变量

| 服务 | 变量 | 说明 |
|---|---|---|
| api | `JWT_SECRET_KEY` | JWT 签名密钥（必填） |
| api | `USER_DATABASE_URL` | 用户数据库 |
| api | `FILE_SERVICE_ADDR` / `TASK_SERVICE_ADDR` | 下游 gRPC 地址 |
| file | `DATABASE_URL` | 文件元数据库 |
| file | `BLOB_BACKEND` | `minio`（默认）、`r2` 或 `aliyun` |
| file | `MINIO_ENDPOINT` / `MINIO_ACCESSKEY` / `MINIO_SECRETACCESSKEY` / `MINIO_SECURE` / `MINIO_BUCKET` | MinIO 配置（`MINIO_BUCKET` 默认 `vox`） |
| file | `R2_ENDPOINT` / `R2_ACCESS_KEY_ID` / `R2_SECRET_ACCESS_KEY` / `R2_BUCKET` | Cloudflare R2 配置（endpoint 不带 `https://`） |
| file | `ALIYUN_REGION` / `ALIYUN_ENDPOINT` / `ALIYUN_ACCESS_KEY_ID` / `ALIYUN_ACCESS_KEY_SECRET` / `ALIYUN_BUCKET` | 阿里云 OSS 配置 |
| file | `PRESIGN_TTL` | 预签名有效期（如 `24h`） |
| task | `DATABASE_URL` | 任务数据库 |
| task | `FILE_SERVICE_ADDR` / `RABBITMQ_ADDR` | 文件服务地址 / MQ 地址 |
| task | `SHORT_AUDIO_SECONDS` | 转码后音频时长阈值（秒，默认 600） |
| transcriber（whisper） | `MODEL_PATH` / `TASK_SERVER_ADDR` / `RABBITMQ_ADDR` | 模型路径、任务服务、MQ |
| transcriber（cloud） | `ELEVENLABS_API_KEY` / `TASK_SERVER_ADDR` / `RABBITMQ_ADDR` / `QUEUE` | ElevenLabs worker，队列默认 `transcribe-short` |
| transcriber（merge） | `TASK_SERVER_ADDR` / `RABBITMQ_ADDR` | 合并 Worker，固定消费 `merge` 队列，用父任务 ID 上报 |
| transcoder | `TASK_SERVER_ADDR` / `RABBITMQ_ADDR` | |
| vocab | `DICT_PATH` | ECDICT CSV 路径 |
