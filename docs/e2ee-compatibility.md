# 小米个人云盘高级数据保护兼容性调查

> 历史调查：2.2.0-dev 已停用 `e2ee`、`--web` 等入口；下文的实验记录和命令不是当前开放功能。未修改账号保护设置。

核对时间：2026-12-29。目标：Linux CLI 在用户通过官方设备授权后，能否独立读写个人云盘中的任意类型文件。

| 公开资料 | 能确认的范围 | 尚未确认 |
| --- | --- | --- |
| [小米账号 SCOPE 列表](https://dev.mi.com/docs/passport/scopes/) | 11000 为云相册，12001 为保存应用数据 | 个人云盘任意路径读写和高级数据保护授权 |
| [CloudKit 客户端指南](https://dev.mi.com/xiaomihyperos/documentation/detail?pId=2017) | 应用数据同步，示例依赖 Android 环境 | Linux 客户端访问已有个人云盘文件 |
| [xiaomi-drive-go 接口笔记](https://github.com/Guyuepp/xiaomi-drive-go/blob/main/docs/api-notes.md) | 现有 Go SDK 支持普通上传；文档注明未测试开启 E2EE 后的上传 | 加密上传及解密下载 |
| [xiaomi-interconnect PR 13](https://github.com/YunZiA/xiaomi-interconnect/pull/13) | 2026-12-28 合并，涉及笔记、待办和相册；作者声明仅用模拟服务和虚构账号联调 | 真实设备验证、个人云盘文件读写 |
| [Oh My Hyper Connect v1.0.0](https://github.com/weijianxian/oh-mi-hyper-connect/releases/tag/v1.0.0) | 发布说明提到资源管理器按需下载授权文件；[同版本功能表](https://github.com/weijianxian/oh-mi-hyper-connect/tree/v1.0.0)明确提到加密云相册，云盘仍未勾选 | 开启高级数据保护后对个人云盘普通文件的下载、上传支持 |

## 可向维护者确认的问题（未发送）

请问在开启高级数据保护的真实账号上，是否已验证从个人云盘下载开启保护后上传的非相册文件，并核对其与本地原件的 SHA-256？是否支持上传新文件并在官方客户端取回？如果支持，是否有可用于 Linux 的公开 SDK、授权指南或兼容性测试说明？

## 验收方法

原生 CLI 已核对下述 ISO 的云端 SHA-1 与本地原件一致。可用 `e2ee verify 云端路径 本地文件` 复核。此项仅检查元数据，不能替代完整下载测试。

使用小型无敏感信息的测试文件。分别验证官方客户端上传 → CLI 下载，以及 CLI 上传 → 官方客户端下载。两个方向都要核对原件和取回文件的字节数、SHA-256。拒绝或取消授权时不应生成最终文件。

用户通过官方网页上传 ISO 后，原生 CLI 只读查询确认云盘中有一个同名文件，大小与本地原件一致（7,232,917,504 字节，约 6.74 GiB），且 `has_encrypt_info=true`。尚未下载核对内容。[官方 FAQ](https://i.mi.com/guide/zh-CN/faq/drive) 的 4GB 说明不能作为客户端拒绝上传或强制分卷的依据。小文件验证通过后，再用该镜像验证大文件传输及完整性。
