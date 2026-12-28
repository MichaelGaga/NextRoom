// Next Room: see and control your other PCs over the home network, with nobody there.
package main

import (
	"os"

	"golang.org/x/sys/windows/svc"
)

func main() {
	if pSetDpiCtx.Find() == nil {
		pSetDpiCtx.Call(^uintptr(3)) // per monitor, version 2
	}
	mode := ""
	if len(os.Args) > 1 {
		mode = os.Args[1]
	}
	switch mode {
	case "--service":
		if err := svc.Run(svcName, service{}); err != nil {
			logf("service: %v", err)
		}
	case "--update":
		if err := updateService(); err != nil {
			logf("update: %v", err)
		}
	case "--agent":
		agent()
	case "--clip":
		clipHelper()
	case "--files":
		filesHelper()
	default:
		openApp(mode)
	}
}
