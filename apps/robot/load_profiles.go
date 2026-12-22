package main

import (
	"fmt"
	"strconv"
	"strings"
)

// ParseRampStages parses comma-separated player scale stages (e.g. "100,500,2000,10000")
// used by C06 staged load testing.
func ParseRampStages(raw string) ([]int, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	stages := make([]int, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil || n < 1 || n > 10000 {
			return nil, fmt.Errorf("invalid ramp stage %q (expected 1..10000)", p)
		}
		stages = append(stages, n)
	}
	return stages, nil
}
