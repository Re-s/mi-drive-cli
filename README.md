# 小米云盘 Linux 客户端（非官方）

## Go 命令行版 2.1.3

Linux amd64 静态可执行文件位于 `bin/mi-drive-cli`。直接运行，或用 `sudo apt install ./mi-drive-cli_2.1.3-1_amd64.deb` 安装为 `mi-drive-cli`。需要系统 CA 证书。与旧版桌面程序可同时安装。

### 个人云盘传输限制

源码构建版原生上传、下载会在 stderr 显示进度、已传大小、平均速度及预计剩余时间。终端内原地刷新，重定向时最多每秒输出一行；`--json` 模式关闭进度。上传进度按 SDK 已确认的分块更新，传输结束且校验通过后显示“完成（已校验）”。实验性网页模式不提供字节进度。

[小米云盘 FAQ 第 7 条](https://i.mi.com/guide/zh-CN/faq/drive)写明单个文件需小于 4GB，但官方网页已接受更大的文件，无法据此确定统一上限。2.1.3 按网页规则选择 4/8/16 MiB 上传块，并为至少 4 GiB 的文件增加每块 `merkleSha1`。6,416,579,261 字节 ZIP 的诊断创建请求已成功，完整 CLI 上传与下载回读验证状态见 [大文件修复记录](docs/large-file-upload.md)。此修改不支持 E2EE，也不保证所有账号或任意大小均可上传。

开启高级数据保护时，原生 Go 模式可识别加密信息，尚未支持加密上传、解密下载。`--web` 仅通过了模拟页面测试，真实加密文件传输尚未验证。参见[原生兼容性调查](docs/e2ee-compatibility.md)。

源码构建版可运行 `./bin/mi-drive-cli e2ee verify tmp/example.iso ./example.iso`。该命令只读查询云端加密标记、大小和 SHA-1，流式读取本地文件进行比对。支持 `--json`。匹配仅说明本地文件与云端元数据一致，无法验证密文完整性或可解密性。已发布的 2.1.1 deb 不含此命令。

### 实验性单文件网页传输

`--web` 默认使用无头浏览器。首次登录或需要设备确认时，加 `--show-browser` 在图形桌面完成授权。CLI 和独立网页需要分别登录。优先使用专用 Chromium，未安装时尝试系统 Edge/Chromium/Chrome。专用浏览器单独安装，未打包到 deb 中：

```sh
python3 -m venv ~/.local/share/mi-drive-cli/web-venv
~/.local/share/mi-drive-cli/web-venv/bin/python -m pip install playwright==1.66.1
PLAYWRIGHT_BROWSERS_PATH=0 ~/.local/share/mi-drive-cli/web-venv/bin/python -m playwright install --no-shell chromium
mi-drive-cli download tmp/example.jpg --web --show-browser -o first.jpg
mi-drive-cli download tmp/example.jpg --web -o example.jpg
mi-drive-cli upload example.txt --web --to tmp
```

首次使用请在 5 分钟内在独立浏览器窗口中登录同一账号，进入云盘根目录，按官网提示授权。浏览器使用配置目录下的 `web-profile` 保存状态，CLI `logout` 只退出 SDK；请在网页单独退出浏览器账号。上传前核对网页账号和目录，在终端输入 `yes`。上传后通过 SDK 查看目录，只有大小和 SHA-1 均匹配才报告成功；超时请先检查云端。下载使用临时空间，校验通过后才写入目标。暂不支持目录、ID、改名或批量操作。依赖简体中文网页控件，网页调整、长列表未渲染或大文件限制可能导致失败。网页模式不会复用日常浏览器配置。

`mi-drive-cli e2ee status` 显示本机功能及是否找到 `xdg-open`。网页授权状态需在浏览器中确认，JSON 中 `browser_authorized` 为 `null`。`mi-drive-cli e2ee open` 通过 `xdg-open` 请求默认浏览器打开 https://i.mi.com/drive 。请在网页完成授权和文件选择、上传或下载。没有图形桌面时可在其他设备手动打开网址。两条命令均无需 CLI 登录。CLI 不读取浏览器凭据、验证码或备份密钥，也不向网页传递文件路径。

`ls` 默认查询每个文件的详情（最多 4 个并发，不下载文件内容），在文件名后标记 `[已加密]` 或 `[加密状态未知]`。`ls --json` 的 `has_encrypt_info` 分别用 `true`、`false`、`null` 表示有加密信息、未检测到加密信息、查询失败。文件夹和 `ls --fast` 跳过检查，不返回该字段。

```sh
./bin/mi-drive-cli --help
./bin/mi-drive-cli --demo ls /工作文档 --json
./bin/mi-drive-cli login
./bin/mi-drive-cli status
./bin/mi-drive-cli ls / --json
./bin/mi-drive-cli info id:1001   # 换成 ls 返回的实际 ID
./bin/mi-drive-cli mkdir -p /备份/文档
./bin/mi-drive-cli upload ./README.md --to /备份/文档 -d
./bin/mi-drive-cli download /备份/文档 -O ./下载
```

`login` 在交互终端显示二维码，登录凭据单独保存在 `$XDG_CONFIG_HOME/mi-drive-cli/auth.json`（默认 `~/.config/mi-drive-cli/auth.json`，0600），可用 `--config-dir` 指定目录。`logout` 只移除该配置文件。`--demo` 使用内存中的只读响应，不访问账号或网络。

`ls`、`search` 自动获取全部页。`upload -r` 递归上传，不跟随树中的符号链接，空文件会报错。上传分块：小于 4 GiB 用 4 MiB，4 GiB 至不足 25 GiB 用 8 MiB，25 GiB 起用 16 MiB；完成后重新读取本地文件核对 SHA-1。下载先写同目录临时文件，核对大小和可用的 SHA-1 后发布，默认拒绝覆盖。`--overwrite` 允许合并目录、替换文件。`rm` 移入回收站，`trash restore ID` 恢复，`trash purge ID --yes` 永久删除。批量操作遇错停止，已完成的更改不会回滚。

`--json` 的执行结果含 `ok`、`results`、`failure`。退出码 0 成功、1 操作或命令校验失败、2 选项解析失败、130 中断。`-d` / `--debug` / `MI_DRIVE_DEBUG=1` 开启 stderr 和文件日志，默认 `~/.local/state/mi-drive-cli/debug.log`，`--log-file` 或 `MI_DRIVE_LOG_FILE` 指定文件并启用调试。仅记录阶段、状态码、耗时、传输字节等诊断信息。

当前 CLI 不支持端到端加密上传或解密。若 `files/create` 返回 11010 且明确要求加密信息，JSON 返回 `failure.reason=e2ee_required`。`info --json` 的 `has_encrypt_info` 表示详情是否带有非空的加密信息。检测到加密信息时下载会在请求存储地址前停止，返回 `e2ee_unsupported`，请使用支持该功能的官方客户端。普通文件下载校验分别报告 `size_mismatch` 和 `sha1_mismatch`。

源码位于 `cmd/mi-drive-cli/`，协议层基于 [xiaomi-drive-go v0.1.0](https://github.com/Guyuepp/xiaomi-drive-go)，通过 `go.mod` 的本地替换使用 `third_party/xiaomi-drive-go/` 中的大文件兼容修复，保留原许可证。构建需要 Go 1.24+ 和 dpkg：`sh packaging/build-cli.sh`；分别测试 CLI 和 SDK：`go test ./...` 与 `(cd third_party/xiaomi-drive-go && go test ./...)`。打包会运行两套测试。默认测试使用模拟服务，不会向真实云盘写入数据。

## 旧版 Python / GTK 桌面客户端 1.2.0

参考[手机端使用手册](https://i.mi.com/guide/zh-CN/drive/feature)和[电脑端使用手册](https://i.mi.com/guide/zh-CN/drive/manage)，将手机的长按菜单改为桌面多选操作栏，上传入口改为文件选择器，移动和复制采用选择目标目录后粘贴。传输列表显示本次运行的任务。删除先进入最近删除，彻底删除不可撤销。批量操作遇错停止，之前完成的项目保留。

项目未提供 APK，未对特定 Android 版本反编译。原生 GTK 4 界面复用项目中已有的 `auth.py`、`client.py` 和 `tasks.py`。线上接口兼容性未通过真实账号验证。请先用非重要文件验证，避免将本程序用作唯一备份。上传按 4 MiB 分块，不设本地 4 GiB 单文件上限；实际可上传大小以账号和服务端限制为准，尚未用真实大文件验证。当前无自动双向同步、文件夹上传入口、跨重启续传。扫码登录由用户主动发起，GUI 不保存登录凭据到磁盘。

Debian 12 / Ubuntu 24.04 等系统：

```sh
sudo apt install ./mi-drive-linux_1.2.0-1_all.deb
mi-drive
```

源码运行（Python 3.10+、GTK 4.8+）：

```sh
sudo apt install python3-gi gir1.2-gtk-4.0 python3-requests
python3 -m mi_drive --demo
python3 -m mi_drive
```

### 调试模式

```sh
mi-drive --debug --demo             # 离线演示 + 调试日志
mi-drive --debug                    # 登录真实账号 + 调试日志
mi-drive --debug --log-file /tmp/mi-drive.log
```

也可以设置环境变量 `MI_DRIVE_DEBUG=1`，或设置 `MI_DRIVE_LOG_FILE=/path/debug.log`（自动启用调试）。

调试模式运行时会在终端、日志文件和界面中的「查看调试日志」窗口实时显示：会话刷新、API 请求状态与耗时、扫码阶段、4 MiB 分块上传的偏移/重试/提交、下载响应与校验、传输任务状态和未预期异常堆栈。默认文件为 `~/.local/state/mi-drive-linux/debug.log`，权限为 `0600`，单文件 2 MiB 并轮转。日志不记录 Token、Cookie、扫码地址或请求表单的具体值，但会包含文件名和云盘 ID，公开分享前请自行检查。

离线演示不会连接账号；模拟上传仅引用本地源文件，预置文件下载生成示例内容，写入所选目录的文件在退出后仍保留。模拟云盘退出后重置。

桌面环境下执行 `python3 -m unittest discover -s tests`。在项目根目录执行 `sh packaging/build.sh` 构建 deb。内置二维码库许可见 `mi_drive/vendor/qrcode/LICENSE`。
