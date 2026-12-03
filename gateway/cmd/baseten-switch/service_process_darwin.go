package main

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func managedServiceProcess() bool {
	pid := os.Getpid()
	proc, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/launchctl", "list")
	cmd.Env = []string{"LC_ALL=C"}
	output, err := cmd.Output()
	if err != nil {
		return true
	}
	return serviceProcessInList(string(output), pid, proc.Eproc.Tdev != -1, func(current int) (int, error) {
		if current == pid {
			return int(proc.Eproc.Ppid), nil
		}
		ancestor, err := unix.SysctlKinfoProc("kern.proc.pid", current)
		if err != nil {
			return 0, err
		}
		return int(ancestor.Eproc.Ppid), nil
	}, func(ancestor int) bool {
		// LaunchServices identifies apps independently of the job label.
		app := exec.CommandContext(ctx, "/usr/bin/lsappinfo", "find", "pid="+strconv.Itoa(ancestor))
		app.Env = cmd.Env
		asn, err := app.Output()
		return err == nil && strings.HasPrefix(strings.TrimSpace(string(asn)), "ASN:0x")
	})
}
