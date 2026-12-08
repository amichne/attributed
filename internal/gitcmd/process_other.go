//go:build !unix

package gitcmd

import "os/exec"

func detach(*exec.Cmd) {}
