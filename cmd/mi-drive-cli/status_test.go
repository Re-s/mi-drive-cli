package main

import (
	"bytes"
	"context"
	"io"
	"log"
	"strings"
	"testing"
)

func TestStatusAndQuotaDistinct(t *testing.T) {
	use(t, demo{})
	for _, cmd := range []string{"status", "quota"} {
		rows, err := execute(context.Background(), options{demo: true}, []string{cmd}, log.New(io.Discard, "", 0))
		if err != nil || len(rows) != 1 {
			t.Fatal(rows, err)
		}
		var out bytes.Buffer
		shellPrint(&out, cmd, rows, nil, false, "human")
		if cmd == "status" {
			if rows[0]["session_valid"] != false || rows[0]["total"] != nil || !strings.Contains(out.String(), "演示模式") || strings.Contains(out.String(), "已用") {
				t.Fatal(rows, out.String())
			}
		} else if rows[0]["total"] == nil || !strings.Contains(out.String(), "已用") {
			t.Fatal(rows, out.String())
		}
	}
	var out bytes.Buffer
	printSessionStatus(&out, result{"demo": false})
	if !strings.Contains(out.String(), "云端会话有效") || strings.Contains(out.String(), "已用") {
		t.Fatal(out.String())
	}
}
