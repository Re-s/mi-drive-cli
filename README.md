# 小米云盘 Linux 客户端（非官方）

## Go 命令行版：2.3.0-dev 本地迭代

当前源码增加交互模式、临时下载直链及分命令帮助；E2EE/实验性网页传输入口暂时停用。系统此前安装的 2.1.3 不会随源码编辑自动升级。开发构建：

```sh
go build -o bin/mi-drive-cli-dev ./cmd/mi-drive-cli
./bin/mi-drive-cli-dev --help
./bin/mi-drive-cli-dev help upload
```

需要 Go 1.24+、系统 CA 证书。[GitHub Releases](https://github.com/Re-s/mi-drive-cli/releases) 提供 AMD64/ARM64 编译后的 Linux 二进制、`.deb` 安装包及 `SHA256SUMS`。认证文件、浏览器配置、日志、临时链接及构建产物不得提交。功能与测试边界见[验收矩阵](docs/acceptance.md)。

### AMD64 / ARM64 构建

```sh
ARCH=amd64 sh packaging/build-cli.sh
ARCH=arm64 sh packaging/build-cli.sh
```

分别生成 `bin/mi-drive-cli-linux-amd64`、`bin/mi-drive-cli-linux-arm64` 及相应架构的 `mi-drive-cli_版本_架构.deb`。构建脚本先在宿主机原生运行测试，再交叉编译，不尝试执行 ARM64 测试二进制。需要 Go 1.24+ 和 dpkg。ARM64 尚未在真实设备运行。

### 文件系统挂载（实验性可写）

```sh
mkdir -p ~/mnt/mi-drive
mi-drive-cli mount /tmp ~/mnt/mi-drive --read-only  # 建议先只读检查
mi-drive-cli mount /tmp ~/mnt/mi-drive             # 卸载后可改为可写
# 在另一个终端卸载：
fusermount3 -u ~/mnt/mi-drive
```

Linux FUSE，前台运行，需要 fuse3 和 `/dev/fuse`，不要 sudo 启动 CLI。首次打开完整缓存文件；关闭/`fsync` 时上传整文件，失败保留本地恢复副本；删除进入云端回收站。默认每次挂载缓存预算 10 GiB，可通过 `--cache-dir`、`--cache-max-size 字节数` 调整。

**并非完整 POSIX 文件系统**：拒绝改名覆盖已有目标，不支持空文件持久化、加密内容、权限设置、锁或数据库；不保证跨设备并发安全。真实内核 FUSE 已用模拟云盘验收，但真实云盘写回挂载尚未验收。使用前请阅读[挂载语义、限制及恢复步骤](docs/mount.md)。

### 交互工作模式

```sh
./bin/mi-drive-cli-dev shell
# 以下在交互提示符中输入：
# cd /tmp
# pwd
# ls
# upload './example file.zip'       默认上传到 /tmp
# download example.zip -o ./out.zip
# link example.zip
# cd ..
# cd -
# lcd /home/me/Downloads
# lpwd
# help
# exit
```

支持引号和反斜杠分词、`cd`/`pwd`、`cd -`、`lcd`/`lpwd`、相对路径及现有文件命令。远程路径相对当前云盘目录，本地路径相对 `lcd` 目录；单次 CLI 命令仍从云盘根目录解析。`search` 是全盘搜索。错误后继续接受下一条命令，Ctrl-D/exit 退出，Ctrl-C 取消操作并退出。

**搜索后批量下载（shell 内）：**

```text
search "*.apk"
download @all -O ./apks
# 或只选择编号 1、3 到 5：
download @1,3-5 -O ./apks
```

shell 搜索结果仅列文件，显示 `@1`、`@2` 等编号；`*.apk` 按文件名匹配（不区分大小写），不会匹配 `.apk.bak`。支持 `*` 和 `?`，模式必须包含普通字符，不支持路径或字符组。先向服务端搜索模式中的最长普通子串、取完全部分页，再在本地过滤；范围是全盘而非当前目录。普通关键词仍为包含匹配。单次非 shell 的 `search` 仍沿用关键词搜索。

`@all`/`@1,3-5` 仅在 shell 的 `download` 中引用最近一次成功搜索的文件 ID，切换目录或执行其他命令不改变编号；下一次搜索（包括失败或空结果）会清除旧编号。重复编号自动去重。同名文件拒绝整批操作，请分批下载到不同目录；下载默认不覆盖已有文件，遇错停止，已完成文件保留。`-O`/`--dest-dir` 相对 `lcd` 目录。若文件名以 `@` 开头，请用 `./@文件名` 表示普通路径。此功能不增加断点续传能力。

终端支持 **Tab 自动补全**命令名、选项、云盘和本地路径，以及方向键移动光标、退格编辑。多个候选时继续按 Tab 查看/选择。`cd`/`lcd` 仅补全目录，`upload` 补全本地路径，`--to` 补全云盘目录；`download -o/-O` 补全本地目标。支持中文、空格及未闭合引号，目录补全后保留 `/` 便于继续输入。云盘补全只读列目录，最多等待 4 秒；离线或权限错误不显示候选、不执行命令。管道输入沿用逐行读取，不启用终端补全。

终端中按 **↑ / ↓** 切换本次会话的历史输入，调出后可编辑，按回车才执行；向下回到最新位置时可恢复当前草稿。最多保留 500 条，仅存在内存，退出后清除，不写磁盘；程序输出的直链不会加入输入历史。补全候选选择期间，方向键仍用于选择候选。

这不是完整 Bash：不执行系统命令，不支持管道、重定向或变量展开，仅 `upload` 支持本地路径通配符，也不持久保存命令历史。登录/退出登录请先退出交互模式。顶层 `shell --json` 拒绝；可在交互模式的单条文件命令加 `--json`，但整个交互输出流不是 JSONL。

shell 内所有命令均可用 `命令 -h` 或 `命令 --help` 查看该命令帮助，例如 `upload -h`、`tree --help`、`lcd -h`；等价于 `help 命令`，不会执行操作。单独输入 `-h` 或 `--help` 显示 shell 总览。

### 多文件与通配符上传

```sh
mi-drive-cli upload a.txt b.txt --to /备份
mi-drive-cli upload '*.jpg' '文档/*.pdf' --to /备份
mi-drive-cli upload -r '照片/2026-*' --to /照片
```

交互 shell 内可直接输入 `upload *.jpg`，相对 `lcd` 所在的本地目录，默认上传到当前云盘目录。外部终端建议给模式加引号，交给 CLI 展开。支持 `*`、`?`、`[abc]`，不支持 `**`；星号不跨目录，但**可以匹配隐藏文件**。已存在的字面路径优先，模式内部按名称排序，重叠的同一绝对路径去重。引号用于保护空格，不会禁止 CLI 通配符展开。

所有模式在上传前统一展开并检查顶层项目，无匹配、空文件、符号链接或未加 `-r` 的目录会报错，不开始上传。递归上传还会先扫描子目录统计文件数和总大小，扫描时发现无效项目会停止。`--name` 只能用于展开后的单文件。扫描后的本地变化或传输错误仍可能中途发生；遇错停止，已完成项目不回滚。

使用 `upload -j 4 '*.mp4'` 或 `upload -r --jobs 4 照片/` 同时上传最多 4 个文件（包括递归子目录中的文件）。`-j` / `--jobs` 支持 1–8，默认 1。并发模式先创建云端目录结构，再并发传输文件；出错后停止派发并取消其余任务，但已经完成的文件和已创建目录不回滚，在途请求也可能在云端完成。多文件并发会增加带宽、内存及磁盘负载，不保证加速；每个文件的 SDK 原已默认最多 4 个分块并行。进度中的速度是所有任务汇总的近期速度，不是每文件速度；活动文件分别显示自身百分比。

`status` 验证云端登录会话，不再重复空间容量；不带参数的 `quota` 显示账号总空间、已用及可用容量。`status --json` 的结果改为登录/会话字段，不再包含容量字段；脚本读取账号容量请使用 `quota --json`。

### 目录大小统计

```sh
# 交互 shell 内
quota                   # 账号容量，保持原有行为
quota .                 # 当前云盘目录及全部子目录的文件总大小
quota 子目录             # 相对当前云盘目录
quota /备份              # 指定云盘目录
quota /备份 --json       # 字节数、文件数、子目录数及 complete 标记

# 外部终端，路径从云盘根目录解析
mi-drive-cli quota /备份
```

目录统计读取全部分页并递归累加当前文件元数据大小，不下载内容，也不查询加密状态。子目录数不含指定根目录；不含回收站或历史版本，不等同账号计费占用。大目录可能较慢，可用 Ctrl-C 取消。读取失败、重复项目或取消会返回错误及已取得的不完整结果（`complete: false`）；解析目标目录失败时没有统计结果。统计不是云端快照，期间发生增删改可能影响结果。

一次上传多个文件（含递归目录中的文件）时，自动显示**总进度**：已校验文件数/总文件数、累计上传字节数/总字节数、总百分比、近期速度及整批预计剩余时间；另标出当前文件名称、文件自身字节数和百分比，无需额外参数。速度按最近约 5 秒的进度回调估算，分块回调稀疏时采样跨度可能更长，不是网卡瞬时速率；没有新回调时不会自行刷新。总百分比按字节计算；文件只有通过上传后校验才计入已完成数，全部操作成功后才显示完成。进度写入 stderr，不混入命令结果；`--json` 模式不输出进度。

### 树形目录浏览

shell 中可以像 `tree` 一样浏览云盘结构：

```text
tree
tree 归档 -L 2
tree / --dirs-only -L 4
```

例如：

```text
/归档
├── 软件/
│   └── example.apk
└── notes.txt
```

`tree` 默认显示当前云盘目录，单次命令 `mi-drive-cli tree` 则从根目录开始；支持目录路径和 `id:ID`。默认最多 3 层，`-L`/`--level` 可设 1–256 层，第一层指直接子项。目录优先、按名称排序，读取目录的全部分页，不下载文件、不额外检查文件加密状态。`--dirs-only` 只显示目录；结尾统计仅覆盖已显示项目，不含根目录，不代表云盘完整数量。读取失败保留部分输出并明确报错。

`mi-drive-cli tree / -L 2 --json` 返回带 `depth`、`tree_prefix`、`depth_limited` 的扁平节点列表和 `tree_summary`，便于程序处理；不会生成下载链接。真实云盘树形遍历尚未验收。

### 文件大小显示

默认文本输出自动使用 `B / KB / MB / GB / TB`（1000 进制），例如 `6.42 GB`；文件列表、详情、配额和传输进度使用同一显示模式。JSON 的大小字段始终为原始字节数。

```sh
mi-drive-cli ls / --size-mode human  # 默认，KB/MB/GB
mi-drive-cli ls / --size-mode bytes  # 精确字节数，如 6416579261 B
mi-drive-cli quota --size-mode iec   # 1024 进制，KiB/MiB/GiB
mi-drive-cli shell --size-mode iec   # 设置本次 shell 的初始模式
```

shell 中输入 `size` 查看当前模式，`size human`、`size bytes`、`size iec` 切换。设置只在当前会话有效，不写入配置；单条命令的 `--size-mode` 可临时覆盖，不改变会话模式。命令和模式值均支持 Tab 补全。

### 临时下载直链

```sh
./bin/mi-drive-cli-dev link /tmp/example.zip
./bin/mi-drive-cli-dev link id:123456 --json
```

文本模式在 stdout 只输出签名 HTTPS 地址，提醒写到 stderr；JSON 的 `expires_at` 来自服务端，未知时为 `null`，不保证固定 24 小时有效。命令本身不下载内容；目录和检测到加密信息的文件拒绝返回直链。真实隔离样本已验证不带 Cookie 访问及 Range 请求成功，但不同节点、有效期和绑定条件仍以服务端响应为准。

**拿到直链即可访问文件，请当作临时凭据保管，不要提交 Git、贴日志或公开分享。** 返回地址不进入 CLI 调试日志。直链失效后重新获取。

### 个人云盘传输限制

原生上传、下载会在 stderr 显示进度、已传大小、平均速度及预计剩余时间。终端内原地刷新，重定向时最多每秒输出一行；`--json` 模式关闭进度。上传进度按 SDK 已确认的分块更新。大小和可用摘要均校验后才发布下载文件；云端缺失 SHA-1 时明确显示“仅大小已校验”，JSON 中分别给出 `size_verified`、`sha1_verified`。

[小米云盘 FAQ 第 7 条](https://i.mi.com/guide/zh-CN/faq/drive)写明单个文件需小于 4GB，但官方网页已接受更大的文件，无法据此确定统一上限。2.1.3 按网页规则选择 4/8/16 MiB 上传块，并为至少 4 GiB 的文件增加每块 `merkleSha1`。6,416,579,261 字节 ZIP 的诊断创建请求已成功，完整 CLI 上传与下载回读验证状态见 [大文件修复记录](docs/large-file-upload.md)。此修改不支持 E2EE，也不保证所有账号或任意大小均可上传。

### E2EE 暂时停用

`e2ee status/open/verify`、`--web` 与 `--show-browser` 入口在执行前返回 `feature_disabled`；不会打开浏览器或更改账号保护设置。保留加密标记检测和下载/直链拦截。加密文件请使用官方客户端；未实现原生加解密。历史调查文档 [E2EE 兼容性](docs/e2ee-compatibility.md) 仅作历史参考，不代表当前开放功能。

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

真实验收需显式运行（会创建隔离测试目录，删除/清理仅针对本次创建的对象；需要已登录）：

```sh
MI_DRIVE_LIVE_TEST=1 python3 tests/live_cli_smoke.py ./bin/mi-drive-cli-dev
```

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
