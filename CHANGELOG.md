# Changelog

本项目的所有重要变更都会记录在此文件中。

格式基于 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.0.0/)，
版本号遵循 [语义化版本](https://semver.org/lang/zh-CN/)。

## [Unreleased]

## [1.0.0] - 2026-12-20

首个公开版本。项目从 2026-02 的单体原型演进为 6 个服务，Web 客户端已移至独立仓库 `vox-web`。

### Added

- **账号**：邮箱注册与登录（邮箱不区分大小写），登录后获得 24 小时有效的 JWT。
- **文件**：通过预签名 URL 直接上传到对象存储，上传后确认完成并记录大小；支持文件列表、下载和删除。
- **文件**：对象存储支持 MinIO 和阿里云 OSS，通过 `BLOB_BACKEND` 切换；预签名链接有效期由 `PRESIGN_TTL` 配置。
- **任务**：创建、列表和查询转写任务；状态包含等待、已派发、处理中、完成、失败，并记录当前阶段。
- **转码**：创建任务后先用 ffmpeg 转码为 16 kHz 单声道 WAV，再进行转写。
- **转写**：本地 whisper 与 ElevenLabs 两种 worker；按音频长度分流到 `transcribe-short` / `transcribe-long`，阈值由 `SHORT_AUDIO_SECONDS` 配置。
- **转写**：自动识别语言，也可手动指定；结果包含全文和逐句时间戳。
- **生词**：基于 ECDICT 提取生词，过滤中考、高考、四级基础词，越生僻越靠前。
- **安全**：下载、删除文件和查询任务时校验归属；worker 上报的任务状态经过白名单校验。
- **部署**：6 个服务全部容器化，`docker compose up -d --build` 一条命令构建并启动；提供 Kubernetes 清单。
- **测试**：01–06 六个服务的场景化单元测试。
- 所有 HTTP 接口统一放在 `/api/v1` 下。

### Changed

- 单体应用拆分为 API、文件、任务、转码、转写、生词 6 个服务（`7753242`）。
- 本地转写从 cgo 调用 whisper.cpp 改为 kronk/bucky 纯 Go 调用，构建不再需要 cgo（`2617ee3`）。
- 生词排序从“出现次数优先”改为“越生僻越靠前”（`7dbecdb`）。
- 邮箱在注册和登录时统一转小写并去除首尾空格（`284835a`）。
- 预签名上传不再发送 `Content-Type`，兼容更多对象存储（`b7a3dae`）。
- 长音频改为提取真实的分段与时间戳，不再使用整段 30 秒窗口（`ab4642a`）。
- Web 客户端移至独立仓库 `vox-web`（`326006e`）。
- Docker Compose 增加 `build:` 配置，镜像不再需要手工逐个构建。
- 生词服务镜像内置 ECDICT 词典，不再依赖本地 `data/` 目录。

### Removed

- 拆分微服务后遗留的单体代码（`7753242`）。
- 未使用的 processor 包和根目录 migrations（`8bb45e8`、`2beb671`）。
- 会调用付费接口的 ElevenLabs live 测试（`85ea041`）。
- cgo whisper 依赖的 `go-audio/wav`（`2617ee3`）。
- Web 客户端及其浏览器测试（`326006e`、`9a04d7d`）。

### Fixed

- worker 上报的 `processing` 状态被白名单拒绝（`ee49823`）。
- RabbitMQ 断线后 publisher 和 consumer 自动重连（`f309358`、`c25bd0e`）。
- 派发任务失败时正确将任务标记为失败（`2c3c7c9`）。
- 删除文件时级联删除其任务和产物（`27c90c2`、`e3ab251`）。
- 数据库连接改为 pgxpool，断线后自动恢复（`2321a8d`）。
- 新机器首次部署时 fileDB 迁移失败（`32b138c`）。
- 转码结果上传缺少 `Content-Length`（`ec06484`）。

[Unreleased]: https://github.com/justyura/vox/compare/v1.0.0...HEAD
[1.0.0]: https://github.com/justyura/vox/releases/tag/v1.0.0
