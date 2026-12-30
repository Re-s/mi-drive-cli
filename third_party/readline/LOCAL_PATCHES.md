# Local readline patch

Source: `github.com/chzyer/readline` v1.5.1 (upstream Go source and tests,
module metadata, README and LICENSE retained).

`complete.go`: compute completion column widths using terminal display cells
for both the typed prefix and candidate suffixes. The upstream code used rune
count for the prefix, causing `bytes.Repeat` to panic for Chinese multi-candidate
completion. Keep at least one column for narrow terminals so candidate navigation
cannot divide by zero.

Regression test: `complete_width_test.go` (Chinese, ASCII and combining prefixes,
terminal widths 1–120, candidate display and navigation).

From the main module, run:

```sh
go test -race github.com/chzyer/readline
```
