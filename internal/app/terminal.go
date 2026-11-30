package app

import "os"

// RawTerminal switches a terminal to raw input for the interactive
// selector. MakeRaw returns the function that restores the previous mode.
type RawTerminal interface {
	MakeRaw() (restore func() error, err error)
}

// DetectTerminal reports whether stdin and stderr are both terminals and,
// when they are and the terminal understands cursor movement, returns the
// raw-mode control for stdin. The control is nil where raw mode is
// unsupported; setup then asks line by line.
func DetectTerminal(stdin, stderr *os.File) (bool, RawTerminal) {
	if !IsTerminal(stdin) || !IsTerminal(stderr) {
		return false, nil
	}
	if term := os.Getenv("TERM"); term == "" || term == "dumb" {
		return true, nil
	}
	return true, newRawTerminal(stdin)
}

// IsTerminal reports whether file is a character device other than the
// null device. It needs no terminal library, so a redirected or piped
// stream, or /dev/null, counts as non-interactive.
func IsTerminal(file *os.File) bool {
	if file == nil {
		return false
	}
	info, err := file.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	null, err := os.Stat(os.DevNull)
	return err != nil || !os.SameFile(info, null)
}
