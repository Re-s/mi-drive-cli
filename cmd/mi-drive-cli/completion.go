package main

import (
	"context"
	"io"
	"log"
	"os"
	"path"
	"sort"
	"strings"
	"time"
	"unicode"

	drive "github.com/Guyuepp/xiaomi-drive-go"
)

// Completion only lists names. It never executes user input or requests links.
type shellCompleter struct {
	ctx        context.Context
	base       options
	cwd, local string
	list       func(string) ([]result, error)
}

// Unlike splitShell, this accepts an unfinished quote at the cursor.
func completionWords(line []rune) (words []string, quote rune, ok bool) {
	var word strings.Builder
	escaped := false
	active := false
	for _, r := range line {
		if !unicode.IsSpace(r) || quote != 0 || escaped {
			active = true
		}
		if escaped {
			word.WriteRune(r)
			escaped = false
			continue
		}
		if quote == '\'' {
			if r == '\'' {
				quote = 0
			} else {
				word.WriteRune(r)
			}
			continue
		}
		if r == '\\' {
			escaped = true
			continue
		}
		if quote == '"' {
			if r == '"' {
				quote = 0
			} else {
				word.WriteRune(r)
			}
			continue
		}
		switch {
		case r == '\'' || r == '"':
			quote = r
		case unicode.IsSpace(r):
			if active {
				words = append(words, word.String())
				word.Reset()
				active = false
			}
		case strings.ContainsRune("|;&<>`", r):
			return nil, 0, false
		default:
			word.WriteRune(r)
		}
	}
	return append(words, word.String()), quote, !escaped
}

func completionEscape(s string, quote rune) string {
	var b strings.Builder
	for _, r := range s {
		if quote == '\'' {
			if r == '\'' {
				b.WriteString("'\\''")
			} else {
				b.WriteRune(r)
			}
		} else {
			if r == '\\' || r == '"' || (quote == 0 && (unicode.IsSpace(r) || strings.ContainsRune("'|;&<>`", r))) {
				b.WriteRune('\\')
			}
			b.WriteRune(r)
		}
	}
	return b.String()
}

var completionFlags = map[string][]string{
	"lls":  {"--all", "-a"},
	"tree": {"--level", "-L", "--dirs-only"},
	"ls":   {"--fast"}, "mkdir": {"--parents", "-p"},
	"upload":   {"--recursive", "-r", "--to", "--name", "--jobs", "-j"},
	"download": {"--output", "-o", "--dest-dir", "-O", "--overwrite"},
	"trash":    {"--yes"},
}

func completionValue(flag string) (kind string, directory, value bool) {
	switch flag {
	case "--to":
		return "remote", true, true
	case "--output", "-o", "--log-file":
		return "local", false, true
	case "--dest-dir", "-O", "--config-dir":
		return "local", true, true
	case "--name", "--level", "-L", "--jobs", "-j":
		return "", false, true
	case "--size-mode":
		return "size", false, true
	}
	return "", false, false
}

func (c *shellCompleter) Do(line []rune, pos int) ([][]rune, int) {
	if pos < 0 || pos > len(line) || (pos < len(line) && !unicode.IsSpace(line[pos])) {
		return nil, 0
	}
	words, quote, ok := completionWords(line[:pos])
	if !ok {
		return nil, 0
	}
	prefix := words[len(words)-1]
	var candidates []string
	add := func(name string, directory bool) {
		if strings.ContainsFunc(name, unicode.IsControl) {
			return
		}
		if !strings.HasPrefix(name, prefix) {
			return
		}
		suffix := completionEscape(strings.TrimPrefix(name, prefix), quote)
		if directory {
			suffix += "/"
		} else {
			if quote != 0 {
				suffix += string(quote)
			}
			suffix += " "
		}
		candidates = append(candidates, suffix)
	}
	if len(words) == 1 {
		for _, name := range []string{"cd", "pwd", "lcd", "lpwd", "lls", "ls", "tree", "info", "link", "mkdir", "rename", "mv", "cp", "rm", "upload", "download", "status", "quota", "search", "trash", "help", "version", "size", "exit", "quit"} {
			add(name, false)
		}
	} else {
		cmd := words[0]
		kind, dirs, expect := "", false, false
		positional := 0
		for _, arg := range words[1 : len(words)-1] {
			if expect {
				expect = false
				kind = ""
				continue
			}
			flag, _, equal := strings.Cut(arg, "=")
			k, d, v := completionValue(flag)
			if v && !equal {
				kind, dirs, expect = k, d, true
				continue
			}
			if !strings.HasPrefix(arg, "-") {
				positional++
			}
		}
		if flag, value, equal := strings.Cut(prefix, "="); equal {
			if k, d, v := completionValue(flag); v {
				kind, dirs, expect = k, d, true
				prefix = value
			}
		}
		if !expect && strings.HasPrefix(prefix, "-") {
			flags := append([]string{"--help", "--json", "--debug", "--log-file", "--config-dir", "--size-mode"}, completionFlags[cmd]...)
			for _, flag := range flags {
				add(flag, false)
			}
		} else {
			if !expect {
				switch cmd {
				case "size":
					if positional == 0 {
						kind = "size"
					}
				case "help":
					for name := range commandDescriptions {
						add(name, false)
					}
				case "trash":
					if positional == 0 {
						for _, name := range []string{"list", "restore", "purge"} {
							add(name, false)
						}
					}
				case "cd", "ls", "tree", "quota":
					kind, dirs = "remote", true
				case "download":
					if strings.HasPrefix(prefix, "@") {
						add("@all", false)
					} else {
						kind = "remote"
					}
				case "info", "link", "rm", "cp", "mv":
					kind = "remote"
				case "rename":
					if positional == 0 {
						kind = "remote"
					}
				case "mkdir":
					kind, dirs = "remote", true
				case "lcd":
					kind, dirs = "local", true
				case "upload", "lls":
					kind = "local"
				}
			}
			if kind == "size" {
				for _, mode := range []string{"human", "bytes", "iec"} {
					add(mode, false)
				}
				kind = ""
			}
			if kind != "" && !strings.HasPrefix(prefix, "id:") {
				dir, base := path.Split(prefix)
				if kind == "local" {
					entries, err := os.ReadDir(localShellPath(c.local, dir))
					if err == nil {
						for _, entry := range entries {
							if dirs && !entry.IsDir() {
								continue
							}
							if strings.HasPrefix(entry.Name(), ".") && !strings.HasPrefix(base, ".") {
								continue
							}
							add(dir+entry.Name(), entry.IsDir())
						}
					}
				} else {
					list := c.list
					if list == nil {
						list = func(folder string) ([]result, error) {
							ctx, cancel := context.WithTimeout(c.ctx, 4*time.Second)
							defer cancel()
							o := c.base
							o.fast = true
							return execute(ctx, o, []string{"ls", folder}, log.New(io.Discard, "", 0))
						}
					}
					rows, err := list(remoteShellPath(c.cwd, dir))
					if err == nil {
						for _, row := range rows {
							name, ok := row["name"].(string)
							if !ok {
								continue
							}
							folder := row["type"] == drive.TypeFolder || row["type"] == "folder"
							if dirs && !folder {
								continue
							}
							add(dir+name, folder)
						}
					}
				}
			}
		}
	}
	sort.Strings(candidates)
	out := make([][]rune, 0, len(candidates))
	for _, s := range candidates {
		out = append(out, []rune(s))
	}
	return out, len([]rune(prefix))
}
