//go:build !windows

package processwatch

import "context"

type WindowsMonitor struct{}

func (WindowsMonitor) RunningProcesses(ctx context.Context) (map[string]bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return map[string]bool{}, nil
}
