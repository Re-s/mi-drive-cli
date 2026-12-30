package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	drive "github.com/Guyuepp/xiaomi-drive-go"
	flag "github.com/spf13/pflag"
)

const cliVersion = "2.3.0-dev.11"

const usage = `mi-drive-cli ` + cliVersion + ` — 小米云盘（非官方）
用法：mi-drive-cli [通用选项] 命令 [参数] [命令选项]

开始使用
  login / status / logout   扫码登录、在线验证、仅清除本地 CLI 凭据
  shell                     交互模式：cd、pwd、相对路径、help、exit
  help [命令]               查看单个命令的默认行为和限制，也可 命令 --help
  version / --version       显示版本

浏览与空间
  ls [目录] [--fast]        列出全部分页；--fast 跳过文件加密标记检查
  tree [目录] [-L 层数] [--dirs-only]  树形显示目录，默认 3 层，只读
  lls [本地路径] [-a]       列出本地文件；-a 包含隐藏项，无需登录
  info 路径                 文件/目录详情；支持 id:数字
  search 关键词             全盘搜索（不局限于交互模式当前目录）
  quota [目录]              无参数查看账号容量；指定目录递归统计大小，shell 内 quota . 为当前目录

传输与链接
  upload [-r] [-j 1–8] 本地路径... [--to /目录] [--name 文件名]
  download 远程路径... [-O 本地目录 | -o 本地文件] [--overwrite]
  link 远程文件             输出临时 HTTPS 下载直链；请勿公开或写入日志

文件管理（真实修改云端，批量遇错停止且不回滚）
  mkdir [-p] 目录           创建目录；-p 补齐父目录
  rename 路径 新名称        改名，不跨目录
  mv 路径... 目录 / cp 路径... 目录
  rm 路径...                移入最近删除
  mount 远程目录 本地空目录   实验性 FUSE 可写挂载（--read-only 可只读）
  trash [list] / trash restore ID... / trash purge ID... --yes

路径与安全
  单次命令的远程路径从根目录解析；shell 中相对当前云盘目录。
  上传默认到根目录（shell 中为当前云盘目录）；下载默认到本地当前目录。
  不执行本地 Bash，不支持管道；仅 upload 支持本地路径通配符。永久删除必须 --yes。
  E2EE 与实验性 --web 入口暂时停用，不修改账号保护设置；加密文件拒绝传输。

通用选项
  --json                    结构化结果（shell 顶层除外）
  --size-mode human|bytes|iec 文件大小显示，默认 human（KB/MB/GB，1000 进制）
  --config-dir 目录         登录配置目录，默认 ~/.config/mi-drive-cli
  -d, --debug / --log-file 文件   调试日志；不记录凭据和直链
  --demo                    离线只读演示（ls/tree/info/search/quota/status/trash list）

示例：mi-drive-cli shell
      mi-drive-cli upload ./example.zip --to /tmp
      mi-drive-cli help download`

type options struct {
	uploadWorkers                                         int
	localAll                                              bool
	treeDepth                                             int
	treeDirs                                              bool
	readOnly                                              bool
	cacheDir                                              string
	cacheMax                                              int64
	sizeMode                                              string
	showBrowser                                           bool
	web                                                   bool
	fast                                                  bool
	json, demo, debug, yes, recursive, parents, overwrite bool
	dir, logfile, to, name, dest, output                  string
}

func parse(argv []string) (o options, a []string, err error) {
	base, _ := os.UserConfigDir()
	f := flag.NewFlagSet("mi-drive-cli", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.BoolVarP(&o.localAll, "all", "a", false, "")
	f.IntVarP(&o.uploadWorkers, "jobs", "j", 1, "")
	f.IntVarP(&o.treeDepth, "level", "L", 3, "")
	f.BoolVar(&o.treeDirs, "dirs-only", false, "")
	f.BoolVar(&o.readOnly, "read-only", false, "")
	f.StringVar(&o.cacheDir, "cache-dir", "", "")
	f.Int64Var(&o.cacheMax, "cache-max-size", 10<<30, "")
	f.StringVar(&o.sizeMode, "size-mode", "human", "")
	f.BoolVar(&o.json, "json", false, "")
	f.BoolVar(&o.fast, "fast", false, "")
	f.BoolVar(&o.web, "web", false, "")
	f.BoolVar(&o.showBrowser, "show-browser", false, "")
	f.BoolVar(&o.demo, "demo", false, "")
	f.BoolVarP(&o.debug, "debug", "d", false, "")
	f.StringVar(&o.logfile, "log-file", os.Getenv("MI_DRIVE_LOG_FILE"), "")
	f.StringVar(&o.dir, "config-dir", filepath.Join(base, "mi-drive-cli"), "")
	f.BoolVar(&o.yes, "yes", false, "")
	f.BoolVarP(&o.recursive, "recursive", "r", false, "")
	f.BoolVarP(&o.parents, "parents", "p", false, "")
	f.BoolVar(&o.overwrite, "overwrite", false, "")
	f.StringVar(&o.to, "to", "/", "")
	f.StringVar(&o.name, "name", "", "")
	f.StringVarP(&o.dest, "dest-dir", "O", ".", "")
	f.StringVarP(&o.output, "output", "o", "", "")
	ver := f.Bool("version", false, "")
	help := f.BoolP("help", "h", false, "")
	if err = f.Parse(argv); err != nil {
		return
	}
	a = f.Args()
	if !validSizeMode(o.sizeMode) {
		err = errors.New("--size-mode 只支持 human、bytes 或 iec")
		return
	}
	if *help || len(a) == 0 {
		if *help && len(a) > 0 {
			a = []string{"help", a[0]}
		} else {
			a = []string{"help"}
		}
	}
	if *ver {
		a = []string{"version"}
	}
	if a[0] == "help" || a[0] == "version" {
		return
	}
	if o.uploadWorkers < 1 || o.uploadWorkers > 8 {
		err = errors.New("--jobs/-j 只支持 1–8")
		return
	}
	if o.uploadWorkers != 1 && a[0] != "upload" {
		err = errors.New("--jobs/-j 仅用于 upload")
		return
	}
	if o.showBrowser && !o.web {
		err = errors.New("--show-browser 需要 --web")
	}
	if o.web && (len(a) != 2 || (a[0] != "upload" && a[0] != "download") || o.recursive || o.name != "" || o.demo) {
		err = errors.New("--web 仅支持单文件")
	}
	allowed := map[string]string{"all": "lls", "level": "tree", "dirs-only": "tree", "fast": "ls", "recursive": "upload", "to": "upload", "name": "upload", "parents": "mkdir", "overwrite": "download", "output": "download", "dest-dir": "download", "yes": "trash", "read-only": "mount", "cache-dir": "mount", "cache-max-size": "mount"}
	f.Visit(func(v *flag.Flag) {
		if cmd := allowed[v.Name]; cmd != "" && cmd != a[0] {
			err = errors.New("选项与命令不匹配")
		}
	})
	if f.Changed("output") && f.Changed("dest-dir") || o.dir == "" || o.to == "" {
		err = errors.New("参数冲突或为空")
	}
	if o.cacheMax <= 0 || (f.Changed("cache-dir") && o.cacheDir == "") {
		err = errors.New("缓存目录不能为空，缓存上限必须大于零")
	}
	if o.treeDepth < 1 || o.treeDepth > 256 {
		err = errors.New("tree 层数必须为 1 到 256")
	}
	return
}

type result map[string]any
type problem struct {
	Message string `json:"error"`
	Code    int    `json:"code,omitempty"`
	Stage   string `json:"stage,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

func (p problem) Error() string { return p.Message }
func fail(s string) error       { return problem{Message: s} }
func explain(err error) problem {
	var p problem
	var api *drive.APIError
	var task *drive.TaskError
	var login *drive.LoginError
	switch {
	case errors.As(err, &p):
		return p
	case errors.Is(err, context.Canceled):
		return problem{Message: "已取消"}
	case errors.Is(err, drive.ErrUnauthorized):
		return problem{Message: "请先执行 mi-drive-cli login", Code: 401}
	case errors.As(err, &api):
		p = problem{Message: "云盘拒绝请求", Code: api.Code, Stage: endpoint(api.Endpoint)}
		if p.Stage == "files/create" {
			p.Message = "创建上传任务失败，尚未传输分块"
			if api.Code == 11010 && (strings.TrimSpace(api.Description) == "需要上传加密信息" || strings.EqualFold(strings.TrimSpace(api.Reason), "user have open e2ee, but have no encryptInfo in params")) {
				p.Reason = "e2ee_required"
				p.Message = "账号要求端到端加密（E2EE），当前 CLI 不支持加密上传。" + webHint
			}
		}
		if api.Code == 11005 {
			p.Message = "目标已有同名项目"
		}
		if api.Code == 11002 {
			p.Message = "文件或目录不存在"
		}
		return p
	case errors.As(err, &task):
		p = problem{Message: "云端文件操作失败", Code: task.Code, Stage: "filemanager"}
		if task.Code == 11010 && (task.Op == "MOVE" || task.Op == "COPY") {
			p.Message = "不能移动或复制目录到自身或子目录"
		}
		return p
	case errors.As(err, &login):
		return problem{Message: "登录失败，请重新扫码", Code: login.Code}
	case errors.Is(err, drive.ErrNotFound):
		return problem{Message: "远程路径不存在"}
	case errors.Is(err, os.ErrExist):
		return problem{Message: "本地目标已存在"}
	case errors.Is(err, os.ErrNotExist):
		return problem{Message: "本地路径不存在"}
	case errors.Is(err, os.ErrPermission):
		return problem{Message: "本地权限不足"}
	default:
		return problem{Message: "操作失败，请检查网络、会话或文件权限"}
	}
}

// Never print raw SDK errors, signed URLs, arbitrary paths or request bodies.
func endpoint(path string) string {
	for _, s := range []string{"files/create", "files/commit", "folders/children", "folders/create", "records/filemanager", "records/taskquery", "status/alldetail", "upload_block_chunk", "serviceLogin", "loginUrl", "search", "trash"} {
		if strings.HasSuffix(path, "/"+s) {
			return s
		}
	}
	return "other"
}

type trace struct {
	next http.RoundTripper
	log  *log.Logger
}

func (t trace) RoundTrip(r *http.Request) (*http.Response, error) {
	if e := r.Context().Err(); e != nil {
		if r.Body != nil {
			r.Body.Close()
		}
		return nil, e
	}
	start := time.Now()
	res, e := t.next.RoundTrip(r)
	status := 0
	if res != nil {
		status = res.StatusCode
	}
	t.log.Printf("%s %s HTTP=%d elapsed=%s", r.Method, endpoint(r.URL.Path), status, time.Since(start).Round(time.Millisecond))
	if e == nil && status == 200 && r.URL.Hostname() == "i.mi.com" && r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/drive/v2/user/files/") {
		if check, ok := r.Context().Value(detailCheck{}).(func(bool)); ok {
			if err := inspectDetail(res, check); err != nil {
				return nil, err
			}
		}
	}
	if e == nil && r.URL.Hostname() == "i.mi.com" && strings.HasPrefix(r.URL.Path, "/drive/") && status != 200 && status != 401 {
		res.Body.Close()
		return nil, problem{Message: fmt.Sprintf("云盘接口返回 HTTP %d", status), Stage: endpoint(r.URL.Path)}
	}
	return res, e
}

type rollingLog struct {
	path string
	file *os.File
	size int64
}

func (w *rollingLog) open() error {
	f, e := os.OpenFile(w.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if e != nil {
		return e
	}
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() {
		f.Close()
		return errors.New("日志目标必须是普通文件")
	}
	if e = f.Chmod(0600); e != nil {
		f.Close()
		return e
	}
	w.file = f
	w.size = st.Size()
	return nil
}

// log.Logger serializes Write calls, including concurrent upload workers.
func (w *rollingLog) Write(p []byte) (int, error) {
	if w.size+int64(len(p)) > 2<<20 {
		if e := os.Rename(w.path+".1", w.path+".2"); e != nil && !os.IsNotExist(e) {
			return 0, e
		}
		if e := os.Rename(w.path, w.path+".1"); e != nil {
			return 0, e
		}
		w.file.Close()
		if e := w.open(); e != nil {
			return 0, e
		}
	}
	n, e := w.file.Write(p)
	w.size += int64(n)
	return n, e
}
func logger(o options) (*log.Logger, func(), error) {
	noop := func() {}
	enabled := regexp.MustCompile(`(?i)^(1|true|on|yes|debug)$`).MatchString(os.Getenv("MI_DRIVE_DEBUG"))
	if !enabled && !o.debug && o.logfile == "" {
		return log.New(io.Discard, "", 0), noop, nil
	}
	if o.logfile == "" {
		base := os.Getenv("XDG_STATE_HOME")
		if base == "" {
			home, _ := os.UserHomeDir()
			base = filepath.Join(home, ".local/state")
		}
		o.logfile = filepath.Join(base, "mi-drive-cli/debug.log")
	}
	if e := os.MkdirAll(filepath.Dir(o.logfile), 0700); e != nil {
		return nil, noop, e
	}
	w := &rollingLog{path: o.logfile}
	if e := w.open(); e != nil {
		return nil, noop, e
	}
	return log.New(io.MultiWriter(os.Stderr, w), "", log.LstdFlags|log.Lmicroseconds), func() { w.file.Close() }, nil
}
func run() (rc int) {
	o, a, e := parse(os.Args[1:])
	if e != nil {
		fmt.Fprintln(os.Stderr, "参数错误，使用 --help 查看用法")
		return 2
	}
	switch a[0] {
	case "help":
		text, err := commandHelp(a[1:])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		fmt.Println(text)
		return 0
	case "version":
		fmt.Println("mi-drive-cli " + cliVersion)
		return 0
	}
	l, closeLog, e := logger(o)
	if e != nil {
		fmt.Fprintln(os.Stderr, "无法打开调试日志")
		return 1
	}
	defer closeLog()
	defer func() {
		if recover() != nil {
			l.Printf("panic\n%s", debug.Stack())
			fmt.Fprintln(os.Stderr, "内部错误")
			rc = 1
		}
	}()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	original := http.DefaultTransport
	transport := original
	defer func() { http.DefaultTransport = original }()
	if o.demo {
		transport = demo{}
	} else if base, ok := original.(*http.Transport); ok {
		clientTransport := base.Clone()
		clientTransport.ResponseHeaderTimeout = 6 * time.Minute
		transport = clientTransport
	}
	http.DefaultTransport = trace{transport, l}
	if a[0] == "mount" {
		if err := runMount(ctx, o, a[1:], l); err != nil {
			fmt.Fprintln(os.Stderr, "挂载错误：", explain(err).Message)
			return 1
		}
		return 0
	}
	if a[0] == "shell" {
		if len(a) != 1 || o.json || o.web || o.showBrowser {
			fmt.Fprintln(os.Stderr, "shell 不接受参数、--json 或 --web")
			return 2
		}
		if err := runShell(ctx, o, l, os.Stdin, os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, "交互模式结束：", explain(err).Message)
			if ctx.Err() != nil {
				return 130
			}
			return 1
		}
		return 0
	}
	rows, e := execute(ctx, o, a, l)
	if ctx.Err() != nil {
		e = ctx.Err()
	}
	var issue *problem
	if e != nil {
		p := explain(e)
		issue = &p
		rc = 1
		if ctx.Err() != nil {
			rc = 130
		}
		l.Printf("failed stage=%s code=%d reason=%s type=%T", p.Stage, p.Code, p.Reason, e)
	}
	if rows == nil {
		rows = []result{}
	}
	if o.json {
		if json.NewEncoder(os.Stdout).Encode(result{"ok": e == nil, "results": rows, "failure": issue}) != nil {
			return 1
		}
	} else {
		for _, row := range rows {
			if printTreeRow(os.Stdout, row) || printLocalRow(os.Stdout, row, o.sizeMode) || printDirectoryQuota(os.Stdout, row, o.sizeMode) {
				continue
			}
			if row["action"] == "status" {
				printSessionStatus(os.Stdout, row)
			} else if row["action"] == "link" {
				fmt.Println(row["url"])
				fmt.Fprintln(os.Stderr, "临时直链具有文件访问权限，请勿公开；有效期以服务端为准。")
			} else if row["name"] != nil {
				label := ""
				if v, checked := row["has_encrypt_info"]; a[0] == "ls" && checked {
					if v == true {
						label = "  [已加密]"
					} else if v == nil {
						label = "  [加密状态未知]"
					}
				}
				fmt.Printf("%v\t%v\t%v\t%q%s\n", row["id"], row["type"], displaySize(row["size"], o.sizeMode), row["name"], label)
				if a[0] == "info" && row["has_encrypt_info"] == true {
					fmt.Println("检测到加密信息，当前 CLI 不支持解密。" + webHint)
				}
			} else if row["total"] != nil {
				fmt.Printf("已用 %s  总量 %s  可用 %s\n", displaySize(row["used"], o.sizeMode), displaySize(row["total"], o.sizeMode), displaySize(row["free"], o.sizeMode))
			} else if row["action"] == "e2ee_verify" {
				fmt.Printf("检测到加密信息，本地大小（%v 字节）及 SHA-1 与云端记录一致。未下载或解密。\n", row["size"])
			} else if row["action"] == "e2ee_status" {
				fmt.Println("CLI：支持识别加密文件，暂不支持本地加解密。")
				fmt.Println("实验性网页传输：--web 默认无头运行，首次登录或授权请同时加 --show-browser。")
				fmt.Println("网页授权：请在浏览器中确认。", driveWeb)
				if row["launcher_available"] == true {
					fmt.Println("已找到 xdg-open。可运行 mi-drive-cli e2ee open 打开网页。")
				} else {
					fmt.Println("未找到 xdg-open，请手动打开网址。")
				}
			} else if row["action"] == "e2ee_open" {
				fmt.Println("已请求默认浏览器打开", driveWeb)
				fmt.Println("请在网页中完成上传或下载。如需授权，仅在小米官方页面输入手机显示的验证码。")
			} else if row["action"] != nil {
				id := row["id"]
				if id == nil {
					id = row["source_id"]
				}
				fmt.Printf("%v\t%v\n", row["action"], id)
			} else {
				fmt.Println("登录成功")
			}
		}
		if issue != nil {
			fmt.Fprint(os.Stderr, "错误：", issue.Message)
			if issue.Stage != "" {
				fmt.Fprint(os.Stderr, " ", issue.Stage)
			}
			if issue.Code != 0 {
				fmt.Fprintf(os.Stderr, " code=%d", issue.Code)
			}
			fmt.Fprintln(os.Stderr)
		} else if len(rows) == 0 {
			fmt.Println("完成")
		}
	}
	return rc
}
func main() { os.Exit(run()) }
