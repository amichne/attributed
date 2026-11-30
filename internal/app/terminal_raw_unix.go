//go:build darwin || linux

package app

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

// fileTerminal controls a terminal's input mode through termios ioctls.
type fileTerminal struct {
	file *os.File
}

func newRawTerminal(file *os.File) RawTerminal {
	return fileTerminal{file: file}
}

// MakeRaw turns off line buffering, echo, and signal keys, so the
// selector reads single keys and handles Ctrl-C itself, which lets it
// restore the terminal before setup exits.
func (terminal fileTerminal) MakeRaw() (func() error, error) {
	fd := terminal.file.Fd()
	var previous syscall.Termios
	if err := termiosIoctl(fd, ioctlGetTermios, &previous); err != nil {
		return nil, fmt.Errorf("read terminal mode: %w", err)
	}
	raw := previous
	raw.Lflag &^= syscall.ICANON | syscall.ECHO | syscall.ISIG | syscall.IEXTEN
	raw.Iflag &^= syscall.IXON
	raw.Cc[syscall.VMIN] = 1
	raw.Cc[syscall.VTIME] = 0
	if err := termiosIoctl(fd, ioctlSetTermios, &raw); err != nil {
		return nil, fmt.Errorf("set raw terminal mode: %w", err)
	}
	return func() error {
		if err := termiosIoctl(fd, ioctlSetTermios, &previous); err != nil {
			return fmt.Errorf("restore terminal mode: %w", err)
		}
		return nil
	}, nil
}

func termiosIoctl(fd uintptr, request uintptr, value *syscall.Termios) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, request, uintptr(unsafe.Pointer(value)))
	if errno != 0 {
		return errno
	}
	return nil
}
