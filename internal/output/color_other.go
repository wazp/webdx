//go:build !windows

package output

import "os"

func enableVirtualTerminal(*os.File) bool { return true }
