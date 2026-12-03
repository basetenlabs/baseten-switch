package main

import (
	"os"
	"strconv"
	"strings"

	"github.com/basetenlabs/baseten-switch/gateway/internal/launchd"
)

var isServiceProcess = managedServiceProcess

func verifyRouterLaunch(configPath string) error {
	if len(routerServiceEnvironment(os.Getenv)) == 0 || !isServiceProcess() {
		return nil
	}
	return verifyManagedRouterEnvironment(configPath)
}

func serviceProcessInList(output string, pid int, terminal bool, parentOf func(int) (int, error), registeredApp func(int) bool) bool {
	header, rows, _ := strings.Cut(output, "\n")
	if strings.Join(strings.Fields(header), " ") != "PID Status Label" {
		return true
	}
	jobs := make(map[int]string)
	for line := range strings.Lines(rows) {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			return true
		}
		if fields[0] == "-" {
			continue
		}
		jobPID, err := strconv.Atoi(fields[0])
		if err != nil {
			return true
		}
		jobs[jobPID] = fields[2]
	}

	// A service can run the router through a wrapper. A terminal or the Mac
	// app can also start a router, and both can themselves be launchd jobs.
	current := pid
	for range 64 {
		if label, ok := jobs[current]; ok {
			if current == pid || label == launchd.RouterLabel || label == launchd.DoorLabel || label == "homebrew.mxcl.baseten-switch" {
				return true
			}
			return !terminal && !(strings.HasPrefix(label, "application.") && registeredApp(current))
		}
		parent, err := parentOf(current)
		if err != nil || parent <= 0 || parent == current {
			return true
		}
		if parent == 1 {
			return !terminal
		}
		current = parent
	}
	return true
}
