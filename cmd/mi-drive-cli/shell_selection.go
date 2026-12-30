package main

import (
	"path"
	"strconv"
	"strings"

	drive "github.com/Guyuepp/xiaomi-drive-go"
)

// Search globs apply to basenames, not paths. Query a literal substring first;
// the SDK retrieves every page before we filter the results locally.
func shellSearchQuery(pattern string) (string, error) {
	if !strings.ContainsAny(pattern, "*?") {
		return pattern, nil
	}
	if strings.ContainsAny(pattern, "[]\\/") {
		return "", fail("搜索文件名模式仅支持 * 和 ?，不支持路径或字符组")
	}
	query := ""
	for _, part := range strings.FieldsFunc(pattern, func(r rune) bool { return r == '*' || r == '?' }) {
		if len(part) > len(query) {
			query = part
		}
	}
	if query == "" {
		return "", fail("搜索模式至少需要一个普通字符，例如 *.apk")
	}
	return query, nil
}

func shellSearchResults(rows []result, pattern string) []result {
	var files []result
	for _, row := range rows {
		if row["type"] == drive.TypeFolder {
			continue
		}
		if strings.ContainsAny(pattern, "*?") {
			name, _ := row["name"].(string)
			matched, err := path.Match(strings.ToLower(pattern), strings.ToLower(name))
			if err != nil || !matched {
				continue
			}
		}
		row["selection"] = len(files) + 1
		files = append(files, row)
	}
	return files
}

// Expand only explicit @ references, never ordinary remote paths. Validate the
// entire selection before executing any download, and deduplicate stable IDs.
func shellDownloadSelection(args []string, rows []result) ([]string, error) {
	out := []string{"download"}
	seen := map[string]bool{}
	names := map[string]string{}
	for _, spec := range args[1:] {
		if !strings.HasPrefix(spec, "@") {
			out = append(out, spec)
			continue
		}
		if len(rows) == 0 {
			return nil, fail("没有可选搜索结果；请先执行 search *.apk")
		}
		var indices []int
		if spec == "@all" {
			for i := range rows {
				indices = append(indices, i)
			}
		} else {
			for _, part := range strings.Split(strings.TrimPrefix(spec, "@"), ",") {
				bounds := strings.Split(part, "-")
				first, err := strconv.Atoi(bounds[0])
				if err != nil || first < 1 || first > len(rows) || len(bounds) > 2 {
					return nil, fail("无效搜索结果编号；使用 @all 或 @1,3-5")
				}
				last := first
				if len(bounds) == 2 {
					last, err = strconv.Atoi(bounds[1])
					if err != nil || last < first || last > len(rows) {
						return nil, fail("无效搜索结果范围")
					}
				}
				for i := first; i <= last; i++ {
					indices = append(indices, i-1)
				}
			}
		}
		for _, i := range indices {
			id, _ := rows[i]["id"].(string)
			name, _ := rows[i]["name"].(string)
			if !numeric.MatchString(id) || id == "0" || drive.ValidateName(name) != nil {
				return nil, fail("搜索结果无效，请重新搜索")
			}
			if seen[id] {
				continue
			}
			if other, ok := names[name]; ok && other != id {
				return nil, fail("所选结果包含同名文件，请分批下载到不同目录")
			}
			names[name], seen[id] = id, true
			out = append(out, "id:"+id)
		}
	}
	return out, nil
}
