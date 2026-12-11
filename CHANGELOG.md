# Changelog

本项目的所有重要变更都会记录在此文件中。

格式基于 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.0.0/)，
版本号遵循 [语义化版本](https://semver.org/lang/zh-CN/)。

## [Unreleased]

## [0.1.0] - 2026-12-11

首个版本，涵盖到目前为止的全部功能。Web 前端已移至独立仓库 `vox-web`。

### Added

- **账号**：邮箱注册与登录（邮箱不区分大小写），登录后获得 24 小时有效的 JWT。
- **文件**：通过预签名 URL 直接上传到对象存储，上传后确认完成并记录大小；支持文件列表、下载和删除。
- **文件**：删除文件时一并删除其转写任务和产物；仍有任务在处理时拒绝删除。
- **文件**：对象存储支持 MinIO 和阿里云 OSS，通过 `BLOB_BACKEND` 切换；预签名链接有效期由 `PRESIGN_TTL` 配置。
- **转写**：创建转写任务后，先用 ffmpeg 统一转码为 16 kHz 单声道 WAV，再进行转写。
- **转写**：按音频时长分流，短音频交给 ElevenLabs 云端转写，长音频交给本地 whisper.cpp；阈值由 `SHORT_AUDIO_SECONDS` 配置，默认 600 秒。
- **转写**：自动识别语言，也可手动指定。
- **转写**：结果包含全文和逐句时间戳。
- **转写**：本地 whisper 通过 kronk/bucky 调用，构建时无需 cgo。
- **任务**：查询任务列表和单个任务的状态（等待、已派发、处理中、完成、失败）以及当前所处阶段。
- **生词**：基于 ECDICT 从文本中挑出生词，过滤中考、高考、四级等基础词和常见词，越生僻越靠前。
- **安全**：下载、删除文件和查询任务时校验归属，只能访问自己的数据；worker 上报的任务状态经过白名单校验。
- **部署**：所有服务容器化，可用 docker-compose 一键启动。
- **部署**：提供 Kubernetes 部署文件，转写 worker 可用 KEDA 按队列长度自动伸缩。
- 所有 HTTP 接口统一放在 `/api/v1` 下。

[Unreleased]: https://github.com/justyura/vox/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/justyura/vox/releases/tag/v0.1.0
