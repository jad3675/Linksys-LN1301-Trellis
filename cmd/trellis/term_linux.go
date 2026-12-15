package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"syscall"
	"unsafe"
)

// readSecret reads a line without echo when stdin is a terminal.
func readSecret(r *bufio.Reader, label string) string {
	fmt.Printf("%s: ", label)
	fd := os.Stdin.Fd()
	var old syscall.Termios
	isTTY := ioctl(fd, syscall.TCGETS, &old) == nil
	if isTTY {
		noecho := old
		noecho.Lflag &^= syscall.ECHO
		_ = ioctl(fd, syscall.TCSETS, &noecho)
		defer func() {
			_ = ioctl(fd, syscall.TCSETS, &old)
			fmt.Println()
		}()
	}
	s, _ := r.ReadString('\n')
	return strings.TrimRight(s, "\r\n")
}

func ioctl(fd uintptr, req uintptr, t *syscall.Termios) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(unsafe.Pointer(t))); e != 0 {
		return e
	}
	return nil
}
