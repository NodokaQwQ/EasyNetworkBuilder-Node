//go:build !linux

package coreadapter

import "os/exec"

func configureCoreProcess(cmd *exec.Cmd) {}
