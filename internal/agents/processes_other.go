//go:build !windows

package agents

// processes is only needed where there is no ps.
func processes() (map[int]*proc, map[int][]int) { return nil, nil }
