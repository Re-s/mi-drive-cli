package main

import (
	"fmt"
	"strconv"
)

func validSizeMode(mode string) bool {
	return mode == "human" || mode == "bytes" || mode == "iec"
}

func formatSize(n float64, mode string) string {
	if mode == "bytes" {
		return fmt.Sprintf("%.0f B", n)
	}
	base, units := 1000.0, []string{"B", "KB", "MB", "GB", "TB", "PB", "EB"}
	if mode == "iec" {
		base, units = 1024, []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}
	}
	i := 0
	for n >= base && i < len(units)-1 {
		n /= base
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%.0f B", n)
	}
	return fmt.Sprintf("%.2f %s", n, units[i])
}

// Preserve integer precision in byte mode; do not modify the result/JSON data.
func displaySize(value any, mode string) string {
	s := fmt.Sprint(value)
	if mode == "bytes" {
		if _, err := strconv.ParseUint(s, 10, 64); err == nil {
			return s + " B"
		}
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return "—"
	}
	return formatSize(n, mode)
}
