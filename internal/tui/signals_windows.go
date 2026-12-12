//go:build windows

package tui

import "os"

func reloadSignals() []os.Signal {
	return nil
}
