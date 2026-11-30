//go:build !darwin && !linux

package app

import "os"

// newRawTerminal reports no raw-mode control on platforms without the
// termios requests setup uses; setup asks line by line there.
func newRawTerminal(*os.File) RawTerminal {
	return nil
}
