package main

import (
	"fmt"
	"io"
)

func printSessionStatus(out io.Writer, row result) {
	if row["demo"] == true {
		fmt.Fprintln(out, "演示模式：未验证真实账号登录状态")
	} else {
		fmt.Fprintln(out, "已登录，云端会话有效；容量信息请使用 quota 查看。")
	}
}
