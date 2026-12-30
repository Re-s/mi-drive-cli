package readline

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestCompleteRefreshDisplayWidth(t *testing.T) {
	for _, prefix := range []string{"ab", "归档", "归档目录", "e\u0301"} {
		for _, width := range []int{1, 2, 6, 20, 80, 120} {
			t.Run(fmt.Sprintf("%s/%d", prefix, width), func(t *testing.T) {
				var out bytes.Buffer
				rs := []rune("download " + prefix)
				op := &Operation{buf: &RuneBuffer{buf: rs, idx: len(rs), width: width, cfg: &Config{}}}
				c := newOpCompleter(&out, op, width)
				c.EnterCompleteMode(len([]rune(prefix)), [][]rune{[]rune("a "), []rune("b ")})
				if c.candidateColNum < 1 || !strings.Contains(out.String(), prefix+"a ") {
					t.Fatalf("invalid layout: columns=%d output=%q", c.candidateColNum, out.String())
				}
				c.EnterCompleteSelectMode()
				c.doSelect()
				for _, key := range []rune{CharNext, CharPrev, CharLineStart, CharLineEnd} {
					c.HandleCompleteSelect(key)
				}
				if c.candidateChoise < 0 || c.candidateChoise >= len(c.candidate) {
					t.Fatal("selection moved outside candidates")
				}
			})
		}
	}
}
