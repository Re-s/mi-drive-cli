package main

import (
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"
	"unicode"

	drive "github.com/Guyuepp/xiaomi-drive-go"
)

func (b *app) tree(spec string) error {
	depth := b.o.treeDepth
	if depth == 0 {
		depth = 3
	}
	if depth < 1 || depth > 256 {
		return fail("tree 层数必须为 1 到 256")
	}
	root, err := b.folder(spec)
	if err != nil {
		return err
	}
	label := spec
	if strings.HasPrefix(spec, "id:") {
		label = root.Name
	}
	add := func(f *drive.File, prefix, name string, level int) {
		b.add(f)
		row := b.rows[len(b.rows)-1]
		row["action"], row["tree_prefix"], row["tree_label"], row["depth"] = "tree", prefix, name, level
		row["depth_limited"] = f.IsDir() && level == depth
	}
	add(root, "", label, 0)
	directories, files := 0, 0
	seen := map[string]bool{root.ID: true}
	var walk func(*drive.File, string, int) error
	walk = func(dir *drive.File, prefix string, level int) error {
		if err := b.ctx.Err(); err != nil {
			return err
		}
		children, err := b.c.List(b.ctx, dir)
		if err != nil {
			return err
		}
		sort.SliceStable(children, func(i, j int) bool {
			a, z := children[i], children[j]
			if a.IsDir() != z.IsDir() {
				return a.IsDir()
			}
			if strings.ToLower(a.Name) != strings.ToLower(z.Name) {
				return strings.ToLower(a.Name) < strings.ToLower(z.Name)
			}
			if a.Name != z.Name {
				return a.Name < z.Name
			}
			return a.ID < z.ID
		})
		visible := children[:0]
		for _, child := range children {
			if !b.o.treeDirs || child.IsDir() {
				visible = append(visible, child)
			}
		}
		for i, child := range visible {
			if err := b.ctx.Err(); err != nil {
				return err
			}
			branch, next := "├── ", prefix+"│   "
			if i == len(visible)-1 {
				branch, next = "└── ", prefix+"    "
			}
			add(child, prefix+branch, child.Name, level)
			if child.IsDir() {
				if seen[child.ID] {
					return fail("tree 遇到重复目录，已停止遍历")
				}
				seen[child.ID] = true
				directories++
				if level < depth {
					if err := walk(child, next, level+1); err != nil {
						return err
					}
				}
			} else {
				files++
			}
		}
		return nil
	}
	if err := walk(root, "", 1); err != nil {
		return err
	}
	b.rows = append(b.rows, result{"action": "tree_summary", "directories": directories, "files": files, "max_depth": depth})
	return nil
}

// Never let a remote name inject terminal control sequences or extra lines.
func treeLabel(name string) string {
	if strings.ContainsFunc(name, unicode.IsControl) {
		return strconv.QuoteToGraphic(name)
	}
	return name
}

func printTreeRow(out io.Writer, row result) bool {
	switch row["action"] {
	case "tree":
		label, _ := row["tree_label"].(string)
		// The root label already identifies the requested directory.
		if row["type"] == drive.TypeFolder && row["depth"] != 0 && !strings.HasSuffix(label, "/") {
			label += "/"
		}
		fmt.Fprintf(out, "%v%s\n", row["tree_prefix"], treeLabel(label))
		return true
	case "tree_summary":
		fmt.Fprintf(out, "\n%v 个目录，%v 个文件（最多 %v 层；仅统计已显示项目）\n", row["directories"], row["files"], row["max_depth"])
		return true
	}
	return false
}

// Keep path normalization consistent with ls in shell and standalone usage.
func treeSpec(args []string) string {
	if len(args) == 0 {
		return "/"
	}
	if strings.HasPrefix(args[0], "id:") {
		return args[0]
	}
	if args[0] == "" {
		return ""
	}
	return path.Join("/", args[0])
}
