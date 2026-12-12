//go:build !windows

package scan

import (
	"context"
	"time"

	"p1labelstudio/internal/link"
)

func runPowerShell(context.Context, string) (string, error) {
	return "", &link.PrinterError{Msg: ErrWindowsOnly}
}

func listComPorts() ([]ComPort, error) { return nil, nil }

func scanBLENearby(time.Duration) []FoundPrinter { return nil }
