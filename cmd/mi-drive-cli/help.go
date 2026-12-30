package main

var commandDescriptions = map[string]string{
	"cd":       "cd [远程目录] | cd -\n  切换 shell 当前云盘目录；省略路径回根目录，cd - 返回上一个目录。仅 shell 内可用。",
	"pwd":      "pwd\n  显示 shell 当前云盘目录。",
	"lcd":      "lcd 本地目录\n  切换 shell 本地工作目录，相对路径基于当前 lcd 目录；不改变进程目录。\n  支持 ~ 和 ~/子目录 指向当前用户主目录；不支持 ~其他用户 或环境变量展开。",
	"lpwd":     "lpwd\n  显示 shell 当前本地工作目录。",
	"size":     "size [human|bytes|iec]\n  查看或切换本次 shell 会话的大小显示模式，不修改文件。",
	"exit":     "exit\n  退出 shell，清除本次会话的内存历史；不会退出云盘账号登录。",
	"quit":     "quit\n  exit 的别名：退出 shell，清除本次会话的内存历史。",
	"lls":      "lls [本地路径] [-a | --all] [--json]\n  列出本地目录的直接子项，或显示指定文件的信息；按名称排序，不递归。\n  shell 内默认 lcd 目录；单次命令默认进程当前目录。支持相对路径和 Tab 本地路径补全。\n  显示权限/类型、大小、名称，符号链接显示目标但不跟随。默认隐藏点开头项目；-a 包含隐藏项目（不列 . 和 ..）。\n  只读本地元数据，无需云盘登录，不发起网络请求，不读取文件内容。\n  --size-mode 控制文本大小显示；JSON 包含原始字节数、绝对 local 路径和修改时间。",
	"tree":     "tree [远程目录] [-L 层数 | --level 层数] [--dirs-only] [--json]\n  只读树形显示云盘目录，目录优先并按名称排序；不下载内容、不查询文件加密状态。\n  默认 3 层，可指定 1–256；第一层为指定目录的直接子项。\n  shell 内默认当前云盘目录，单次命令默认根目录；支持相对路径和 id:ID。\n  --dirs-only 只显示目录；统计不含根目录，仅统计已显示项目，不代表完整云盘数量。\n  --json 输出扁平结果，含 depth、tree_prefix、depth_limited 和末尾 tree_summary。\n  子目录读取失败时返回错误及已取得的部分结果；不会将不完整遍历报告为成功。",
	"mount":    "mount 远程目录 本地空目录 [--read-only] [--cache-dir 目录] [--cache-max-size 字节数]\n  Linux FUSE 实验性可写挂载，前台运行；需要 /dev/fuse 和 fuse3。请勿 sudo 运行。\n  打开文件时完整缓存，写入先落本地，关闭/ fsync 时上传整文件；失败保留恢复副本。\n  默认缓存 ~/.cache/mi-drive-cli/mount，权限须为 0700，上限每次挂载 10 GiB。\n  删除进入回收站；改名/移动拒绝覆盖已有目标，不支持空文件持久化和加密文件。\n  无原子替换、跨设备并发保证、软硬链接、锁、mmap 写入或权限/时间戳设置；不适合数据库。\n  Ctrl-C 或 fusermount3 -u 挂载点 卸载；先关闭使用文件的程序。失败缓存不会自动重放。\n  不接受 --json；请退出 shell 后运行。详见 docs/mount.md。",
	"login":    "login\n  在交互终端显示二维码，扫码并确认后保存凭据（0600）。已有凭据不保证仍有效。",
	"logout":   "logout\n  仅删除当前 --config-dir 下的 auth.json；不会退出官方网页，也不会删除云端文件。",
	"status":   "status\n  请求云端接口验证当前登录凭据和会话是否有效；不是仅检查本地凭据存在。\n  只显示登录状态，不再重复容量信息；查看空间用量请使用 quota。\n  JSON 返回 logged_in、session_valid 和 demo；演示模式不验证真实会话。",
	"quota":    "quota [远程目录] [--json]\n  无参数：显示账号总空间、已用和可用容量，保持原有行为。\n  指定目录：递归累加目录及全部子目录中当前文件的大小，并显示文件数、子目录数（不含指定根目录）。\n  shell 内 quota . 统计当前云盘目录；quota 子目录 使用相对云盘路径，quota /路径 或 quota id:ID 指定目录。\n  单次命令的目录路径从云盘根目录解析；本地工作目录不会影响云盘路径。\n  只读列出全部分页，不下载文件、不查询文件加密信息；大目录可能耗时较长，可 Ctrl-C 取消。\n  这是文件逻辑大小，不含回收站、历史版本，不等同服务端计费占用；统计期间云端变更可能影响结果，并非快照。\n  读取失败或发现重复项目则报错并标记部分统计不完整；不会将部分结果报告为成功。\n  目录 JSON 返回 action=directory_quota、path、id、size（字节）、files、directories、complete；账号容量 JSON 保持不变。",
	"ls":       "ls [远程目录] [--fast]\n  默认列出根目录全部分页。默认查询文件加密标记；--fast 跳过该查询。\n  路径命令默认从云盘根目录解析；shell 中相对当前云盘目录。",
	"info":     "info 远程路径或id:ID\n  显示文件或目录元数据。普通文件另查详情中的加密标记，不下载内容。",
	"search":   "search 关键词\n  全盘搜索并获取全部分页，不局限于 shell 当前目录。\n  shell 内另支持 search \"*.apk\"（文件名 * / ? 匹配，不区分大小写），只列文件并编号。\n  随后 download @all 或 download @1,3-5 -O 本地目录；新搜索会清除旧编号。",
	"mkdir":    "mkdir [-p] 远程目录\n  创建目录；-p 创建缺失父目录。非 -p 模式要求父目录已存在。",
	"rename":   "rename 远程路径 新名称\n  仅修改名称，不接受带斜杠的新名称；跨目录请用 mv。",
	"mv":       "mv 远程路径... 目标目录\n  将指定项目移动到已存在目录；批量操作遇错停止，不回滚已完成项目。",
	"cp":       "cp 远程路径... 目标目录\n  在云端复制到已存在目录；批量操作遇错停止，不回滚已完成项目。",
	"rm":       "rm 远程路径...\n  将指定项目移入最近删除，不是永久删除。",
	"trash":    "trash [list]\ntrash restore ID...\ntrash purge ID... --yes\n  ID 必须来自 trash list。查看最近删除、恢复或永久删除；purge 不可恢复，必须 --yes。\n  删除目录时服务端会将其中的文件分别放入最近删除，原目录 ID 不是回收站记录 ID。",
	"upload":   "upload [-r] [-j 并发文件数] 本地路径或通配符... [--to 远程目录] [--name 新名称]\n  多文件：upload a.txt b.txt；通配符：upload '*.jpg' '文档/*.pdf'。\n  shell 内相对 lcd 目录，单次命令相对进程当前目录。外部终端建议给模式加引号，由 CLI 展开。\n  支持 *、?、[abc]，* 不跨目录但可匹配隐藏项；不支持 **。引号只保护空格，不禁止 CLI 展开。\n  已存在的字面路径优先；每个模式按名称排序，重叠的同一绝对路径仅上传一次。\n  所有模式先展开并检查顶层项目，递归扫描统计文件数和总大小；无匹配或扫描发现无效项目则不开始上传。\n  默认上传到根目录（shell 中默认当前云盘目录）。同名文件由服务端处理，可能自动改名。\n  --name 仅用于展开后的单文件。目录需 -r；不跟随符号链接，空文件拒绝上传。\n  -j / --jobs 1–8：同时上传的文件数，默认 1；递归目录中的文件也可并发。\n  并发时先创建目录结构，再传文件；会增加带宽、内存和磁盘负载，不保证更快。SDK 每个文件原已默认最多 4 块并行。\n  多文件显示汇总进度、活动文件各自进度、已校验文件数、近期汇总速度和整批预计剩余时间；--json 静默。\n  速度按最近约 5 秒的进度回调估算，回调稀疏时采样跨度可能更长，不是网卡瞬时速率。\n  遇错停止派发并取消其余任务；已完成项目及已创建目录不回滚，取消时在途请求仍可能在云端完成。\n  按文件大小选择 4/8/16 MiB 块，结束核对大小、目录和 SHA-1。\n  无跨进程断点续传。大文件完整验证状态见 docs/large-file-upload.md。",
	"download": "download 远程路径... [-O 本地目录 | -o 本地文件] [--overwrite]\n  默认保存到本地当前目录；-o 仅用于单个目标。目录递归下载，但不允许下载云盘根目录。\n  shell 内可用 download @all 或 download @1,3-5 引用最近搜索结果；同名文件需分批下载。\n  写入临时文件，核对大小及可用 SHA-1 后发布；缺失 SHA-1 时明确显示仅大小已校验。\n  默认拒绝覆盖；--overwrite 允许替换文件或合并目录。加密文件在传输前拒绝。\n  批量下载遇错停止，保留已完成文件；无断点续传。",
	"link":     "link 远程文件或id:ID [--json]\n  获取服务端签名的临时 HTTPS 下载地址，不下载文件内容。目录和加密文件拒绝。\n  文本模式仅在 stdout 输出地址；--json 包含 expires_at（未知时 null）。\n  地址具有文件访问权限，请勿公开、写入 Git 或日志；过期后重新获取。\n  免 Cookie 与 Range 是否可用以实际存储节点响应为准，不保证固定有效期。",
	"shell":    "shell\n  交互模式，支持 cd/pwd、lcd/lpwd、lls、引号与相对路径；help 查看详细说明。\n  终端支持 Tab 补全，左右键移动光标；上下键切换本次会话历史输入，可编辑后回车执行。\n  历史最多 500 条，仅保存在内存中，退出后清除，不写入历史文件。\n  不是本地 Bash，不执行系统命令；无管道、重定向或变量展开，仅 upload 支持本地路径通配符。\n  Ctrl-D 或 exit 退出；顶层不支持 --json，单条交互命令可使用 --json。",
	"version":  "version | --version\n  显示 CLI 版本。",
	"help":     "help [命令] | 命令 --help\n  查看总览或单个命令的用法、默认行为和限制。",
}

func commandHelp(args []string) (string, error) {
	if len(args) == 0 {
		return usage, nil
	}
	if len(args) != 1 {
		return "", fail("用法：help [命令]")
	}
	text, ok := commandDescriptions[args[0]]
	if !ok {
		return "", fail("未知或暂未开放的命令；使用 --help 查看可用功能")
	}
	return text + "\n\n通用：--config-dir 目录、--json（shell 顶层除外）、-d/--debug、--log-file 文件。\n大小显示：--size-mode human|bytes|iec，默认 human（1000 进制 KB/MB/GB）；JSON 始终为字节数。\nshell 内用 size [human|bytes|iec] 查看或切换本次会话。", nil
}
