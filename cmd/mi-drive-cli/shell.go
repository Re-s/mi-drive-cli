package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"

	drive "github.com/Guyuepp/xiaomi-drive-go"
	"github.com/chzyer/readline"
)

const shellHelp = `云盘交互模式（不是本地 Bash）：
  pwd | cd [远程目录] | cd - | ls [目录] | info 文件 | link 文件
  tree [目录] [-L 层数] [--dirs-only]  树形显示，默认当前目录、最多 3 层
  mkdir [-p] 目录 | rename 路径 新名称 | mv/cp 路径... 目录 | rm 路径...
  upload 本地路径... [--to 远程目录] | download 远程路径... [-o 本地文件]
  lcd 本地目录 | lpwd | lls [本地路径] [-a] | status | quota | search 关键词或文件名模式 | trash ...
  search "*.apk"  全盘搜索 APK 文件并编号（不区分大小写，支持 * 和 ?）
  download @all [-O 本地目录] | download @1,3-5 [-O 本地目录]
  @ 引用最近一次搜索结果；同名文件需分批下载到不同目录。其他命令不会改变编号。
  help [命令] | 命令 -h / --help | exit | quit
  size [human|bytes|iec]  查看/切换本次会话大小显示；默认 human（KB/MB/GB，1000 进制）
远程路径相对当前云盘目录；上传默认到当前云盘目录。
本地路径相对 lcd 目录（不会改变程序进程目录）；支持 ~、~/子目录、引号和反斜杠。
终端支持 Tab 补全命令、选项、本地/云盘路径；多候选时继续按 Tab 查看/选择。
↑/↓ 切换本次会话的历史输入（最多 500 条），可编辑后回车执行；退出后清除，不写磁盘。
cd/lcd 只补全目录，upload 补全本地路径，--to 补全云盘目录；支持方向键编辑。
云盘补全只读列目录，最多等待 4 秒；失败不改动输入。管道输入不启用行编辑。
upload 支持多文件及本地通配符 *、?、[abc]（可匹配隐藏项）；目录仍需 -r。
支持单条命令的 --json；不支持管道、重定向、变量展开或执行本地程序。
Ctrl-D 退出；Ctrl-C 取消操作并退出。不会将命令或直链写入历史文件。`

// splitShell only tokenizes; input is never sent to a system shell.
func splitShell(line string) ([]string, error) {
	var args []string
	var word strings.Builder
	var quote rune
	escaped, active := false, false
	flush := func() {
		if active {
			args = append(args, word.String())
			word.Reset()
			active = false
		}
	}
	for _, ch := range line {
		if escaped {
			word.WriteRune(ch)
			escaped = false
			active = true
			continue
		}
		if quote == '\'' {
			if ch == '\'' {
				quote = 0
			} else {
				word.WriteRune(ch)
			}
			continue
		}
		if ch == '\\' {
			escaped = true
			active = true
			continue
		}
		if quote == '"' {
			if ch == '"' {
				quote = 0
			} else {
				word.WriteRune(ch)
			}
			continue
		}
		switch {
		case ch == '\'' || ch == '"':
			quote = ch
			active = true
		case unicode.IsSpace(ch):
			flush()
		case strings.ContainsRune("|;&<>`", ch):
			return nil, fail("不支持 Bash 运算符、管道或重定向；特殊文件名请使用引号")
		default:
			word.WriteRune(ch)
			active = true
		}
	}
	if escaped || quote != 0 {
		return nil, fail("引号或转义未结束；请在一行内输入完整命令")
	}
	flush()
	return args, nil
}

func remoteShellPath(cwd, spec string) string {
	if strings.HasPrefix(spec, "id:") {
		return spec
	}
	if strings.HasPrefix(spec, "/") {
		return path.Clean(spec)
	}
	return path.Join(cwd, spec)
}

func localShellPath(cwd, spec string) string {
	// Expand only the current user's home, never ~user or remote paths.
	if spec == "~" || strings.HasPrefix(spec, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			if spec == "~" {
				return filepath.Clean(home)
			}
			return filepath.Join(home, spec[2:])
		}
	}
	if filepath.IsAbs(spec) {
		return filepath.Clean(spec)
	}
	return filepath.Join(cwd, spec)
}

func shellPaths(cwd, local string, o *options, a []string, explicitTo bool) {
	remote := func(i int) { a[i] = remoteShellPath(cwd, a[i]) }
	switch a[0] {
	case "lls":
		for i := 1; i < len(a); i++ {
			a[i] = localShellPath(local, a[i])
		}
	case "ls", "tree":
		if len(a) == 1 {
			a = append(a, cwd)
		} else {
			remote(1)
		}
	case "info", "link", "mkdir", "quota":
		if len(a) > 1 {
			remote(1)
		}
	case "rename":
		if len(a) > 1 {
			remote(1)
		}
	case "cp", "mv", "rm", "download":
		for i := 1; i < len(a); i++ {
			remote(i)
		}
	case "upload":
		for i := 1; i < len(a); i++ {
			a[i] = localShellPath(local, a[i])
		}
		if !explicitTo {
			o.to = cwd
		} else {
			o.to = remoteShellPath(cwd, o.to)
		}
	}
	if a[0] == "download" {
		if o.output != "" {
			o.output = localShellPath(local, o.output)
		}
		o.dest = localShellPath(local, o.dest)
	}
}

func shellPrint(out io.Writer, cmd string, rows []result, err error, jsonMode bool, sizeMode string) {
	if jsonMode {
		var issue any
		if err != nil {
			issue = explain(err)
		}
		if rows == nil {
			rows = []result{}
		}
		_ = json.NewEncoder(out).Encode(result{"ok": err == nil, "results": rows, "failure": issue})
		return
	}
	for _, row := range rows {
		if printTreeRow(out, row) || printLocalRow(out, row, sizeMode) || printDirectoryQuota(out, row, sizeMode) {
			continue
		}
		switch {
		case row["action"] == "status":
			printSessionStatus(out, row)
		case row["action"] == "link":
			fmt.Fprintln(out, row["url"])
		case row["name"] != nil:
			if row["selection"] != nil {
				fmt.Fprintf(out, "@%v\t", row["selection"])
			}
			label := ""
			if row["has_encrypt_info"] == true {
				label = " [已加密]"
			}
			fmt.Fprintf(out, "%v\t%v\t%v\t%q%s\n", row["id"], row["type"], displaySize(row["size"], sizeMode), row["name"], label)
		case row["total"] != nil:
			fmt.Fprintf(out, "已用 %s  总量 %s  可用 %s\n", displaySize(row["used"], sizeMode), displaySize(row["total"], sizeMode), displaySize(row["free"], sizeMode))
		default:
			b, _ := json.Marshal(row)
			fmt.Fprintln(out, string(b))
		}
	}
}

func runShell(ctx context.Context, base options, l *log.Logger, in io.Reader, out, errOut io.Writer) error {
	local, err := os.Getwd()
	if err != nil {
		return err
	}
	cwd, previous := "/", "/"
	var searchRows []result
	sizeMode := base.sizeMode
	if sizeMode == "" {
		sizeMode = "human"
	}
	var editor *readline.Instance
	completer := &shellCompleter{ctx: ctx, base: base}
	if in == os.Stdin && out == os.Stdout && readline.DefaultIsTerminal() {
		editor, err = readline.NewEx(&readline.Config{
			// Keep recall in memory only: commands can contain bearer URLs.
			AutoComplete: completer, HistoryLimit: 500, HistoryFile: "",
			Stdout: out, Stderr: errOut,
		})
		if err != nil {
			return err
		}
		defer editor.Close()
	}
	fmt.Fprintln(out, "小米云盘交互模式；help 查看帮助，exit 退出。E2EE 暂时停用。")
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 4096), 64<<10)
	type inputLine struct {
		text string
		err  error
		eof  bool
	}
	lines := make(chan inputLine)
	type inputRequest struct{ prompt, cwd, local string }
	requests := make(chan inputRequest)
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			var request inputRequest
			select {
			case request = <-requests:
			case <-done:
				return
			}
			var line inputLine
			if editor != nil {
				completer.cwd, completer.local = request.cwd, request.local
				editor.SetPrompt(request.prompt)
				line.text, line.err = editor.Readline()
				if line.err == readline.ErrInterrupt {
					line.err = context.Canceled
				}
				line.eof = line.err != nil
				if line.err == io.EOF {
					line.err = nil
				}
			} else {
				fmt.Fprint(out, request.prompt)
				if scanner.Scan() {
					line.text = scanner.Text()
				} else {
					line.err, line.eof = scanner.Err(), true
				}
			}
			select {
			case lines <- line:
			case <-done:
				return
			}
			if line.eof {
				return
			}
		}
	}()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		select {
		case requests <- inputRequest{fmt.Sprintf("mi-drive:%q> ", cwd), cwd, local}:
		case <-ctx.Done():
			return ctx.Err()
		}
		var line inputLine
		select {
		case <-ctx.Done():
			return ctx.Err()
		case line = <-lines:
		}
		if line.eof {
			return line.err
		}
		argv, err := splitShell(line.text)
		if err != nil {
			fmt.Fprintln(errOut, "错误：", err)
			continue
		}
		if len(argv) == 0 {
			continue
		}
		cmd := argv[0]
		// Handle help before built-ins or any session-state changes. A literal
		// -h/--help after -- remains a positional argument.
		showHelp := false
		for _, arg := range argv {
			if arg == "--" {
				break
			}
			if arg == "-h" || arg == "--help" {
				showHelp = true
				break
			}
		}
		if showHelp {
			if cmd == "-h" || cmd == "--help" {
				fmt.Fprintln(out, shellHelp)
			} else if text, err := commandHelp([]string{cmd}); err != nil {
				fmt.Fprintln(errOut, err)
			} else {
				fmt.Fprintln(out, text)
			}
			continue
		}
		if cmd == "search" {
			// Never leave an older selection active after a failed search.
			searchRows = nil
		}
		switch cmd {
		case "size":
			if len(argv) > 2 || (len(argv) == 2 && !validSizeMode(argv[1])) {
				fmt.Fprintln(errOut, "用法：size [human|bytes|iec]")
				continue
			}
			if len(argv) == 2 {
				sizeMode = argv[1]
			}
			fmt.Fprintln(out, "文件大小显示：", sizeMode)
			continue
		case "exit", "quit":
			if len(argv) != 1 {
				fmt.Fprintln(errOut, "exit 不接受参数")
				continue
			}
			return nil
		case "help":
			if len(argv) == 1 {
				fmt.Fprintln(out, shellHelp)
			} else {
				text, err := commandHelp(argv[1:])
				if err != nil {
					fmt.Fprintln(errOut, err)
				} else {
					fmt.Fprintln(out, text)
				}
			}
			continue
		case "pwd":
			if len(argv) != 1 {
				fmt.Fprintln(errOut, "pwd 不接受参数")
				continue
			}
			fmt.Fprintln(out, cwd)
			continue
		case "lpwd":
			if len(argv) != 1 {
				fmt.Fprintln(errOut, "lpwd 不接受参数")
				continue
			}
			fmt.Fprintln(out, local)
			continue
		case "lcd":
			if len(argv) != 2 {
				fmt.Fprintln(errOut, "用法：lcd 本地目录")
				continue
			}
			next := localShellPath(local, argv[1])
			st, err := os.Stat(next)
			if err != nil || !st.IsDir() {
				fmt.Fprintln(errOut, "本地目录不存在或不可访问")
				continue
			}
			local = next
			continue
		case "cd":
			if len(argv) > 2 {
				fmt.Fprintln(errOut, "用法：cd [远程目录]")
				continue
			}
			next := "/"
			if len(argv) == 2 {
				if argv[1] == "-" {
					next = previous
				} else {
					next = remoteShellPath(cwd, argv[1])
				}
			}
			if strings.HasPrefix(next, "id:") {
				fmt.Fprintln(errOut, "cd 请使用目录路径而非 ID")
				continue
			}
			rows, err := execute(ctx, base, []string{"info", next}, l)
			if err != nil {
				fmt.Fprintln(errOut, "错误：", explain(err).Message)
				continue
			}
			if len(rows) != 1 || rows[0]["type"] != drive.TypeFolder {
				fmt.Fprintln(errOut, "目标不是目录")
				continue
			}
			previous, cwd = cwd, next
			continue
		case "shell", "login", "logout", "mount":
			fmt.Fprintln(errOut, "请退出交互模式后执行此命令")
			continue
		}
		seed := []string{"--config-dir", base.dir, "--size-mode", sizeMode}
		if base.demo {
			seed = append(seed, "--demo")
		}
		o, args, err := parse(append(seed, argv...))
		if err != nil {
			fmt.Fprintln(errOut, "参数错误，输入 help 查看帮助")
			continue
		}
		if args[0] == "help" {
			if len(args) == 1 {
				fmt.Fprintln(out, shellHelp)
			} else if text, helpErr := commandHelp(args[1:]); helpErr != nil {
				fmt.Fprintln(errOut, helpErr)
			} else {
				fmt.Fprintln(out, text)
			}
			continue
		}
		if args[0] == "version" {
			fmt.Fprintln(out, "mi-drive-cli "+cliVersion)
			continue
		}
		// ls with no argument must be materialized before rewriting paths.
		if (args[0] == "ls" || args[0] == "tree") && len(args) == 1 {
			args = append(args, cwd)
		}
		if args[0] == "lls" && len(args) == 1 {
			args = append(args, local)
		}
		explicitTo := false
		for _, arg := range argv {
			if arg == "--to" || strings.HasPrefix(arg, "--to=") {
				explicitTo = true
			}
		}
		searchPattern := ""
		if args[0] == "search" {
			if len(args) == 2 {
				searchPattern = args[1]
				args[1], err = shellSearchQuery(searchPattern)
				if err != nil {
					fmt.Fprintln(errOut, "错误：", err)
					continue
				}
			}
		}
		if args[0] == "download" {
			args, err = shellDownloadSelection(args, searchRows)
			if err != nil {
				fmt.Fprintln(errOut, "错误：", err)
				continue
			}
		}
		shellPaths(cwd, local, &o, args, explicitTo)
		commandLog := l
		closeLog := func() {}
		if o.debug || o.logfile != "" {
			commandLog, closeLog, err = logger(o)
			if err != nil {
				fmt.Fprintln(errOut, "无法打开调试日志")
				continue
			}
		}
		rows, err := execute(ctx, o, args, commandLog)
		closeLog()
		if args[0] == "search" && err == nil {
			rows = shellSearchResults(rows, searchPattern)
			searchRows = rows
			if !o.json {
				fmt.Fprintf(out, "找到 %d 个文件；download @all 下载全部，download @1,3-5 选择下载（-O 指定本地目录）。\n", len(rows))
			}
		}
		shellPrint(out, args[0], rows, err, o.json, o.sizeMode)
		if err != nil && !o.json {
			fmt.Fprintln(errOut, "错误：", explain(err).Message)
		}
	}
}
