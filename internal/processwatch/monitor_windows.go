//go:build windows

package processwatch

import (
	"context"

	"github.com/StackExchange/wmi"
)

type processInfo struct {
	Name string
}

type WindowsMonitor struct{}

func (WindowsMonitor) RunningProcesses(ctx context.Context) (map[string]bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var processes []processInfo
	if err := wmi.Query("SELECT Name FROM Win32_Process", &processes); err != nil {
		return nil, err
	}
	result := make(map[string]bool)
	for _, process := range processes {
		if process.Name != "" {
			result[process.Name] = true
		}
	}
	return result, ctx.Err()
}
