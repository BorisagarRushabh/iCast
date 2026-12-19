package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

// hideConsole stops Windows from opening a console window for a console program started
// by the windowless launcher.
func hideConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}

func showError(msg string) {
	user32 := syscall.NewLazyDLL("user32.dll")
	t, _ := syscall.UTF16PtrFromString("iCast")
	m, _ := syscall.UTF16PtrFromString(msg)
	user32.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x10) // MB_ICONERROR
}

// cmdInstall creates a Start Menu shortcut to the windowless launcher, so iCast can be
// found in Start and pinned to Start or the taskbar.
func cmdInstall() int {
	self, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	target := filepath.Join(filepath.Dir(self), "iCast.exe")
	if _, err := os.Stat(target); err != nil {
		fmt.Fprintln(os.Stderr, "error: iCast.exe not found next to", self)
		return 1
	}
	lnk := filepath.Join(os.Getenv("APPDATA"), "Microsoft", "Windows", "Start Menu", "Programs", "iCast.lnk")
	// Paths go inside single-quoted PowerShell strings, where a quote is written twice;
	// without this, a folder name containing a quote could inject commands.
	q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	script := fmt.Sprintf(`$s=(New-Object -ComObject WScript.Shell).CreateShortcut(%s);$s.TargetPath=%s;$s.WorkingDirectory=%s;$s.IconLocation=%s;$s.Description='Mirror and control an iPhone or iPad';$s.Save()`,
		q(lnk), q(target), q(filepath.Dir(target)), q(target+",0"))
	out, err := exec.Command("powershell", "-NoProfile", "-Command", script).CombinedOutput()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err, string(out))
		return 1
	}
	fmt.Println("Created", lnk)
	fmt.Println("Open Start, type iCast, then right-click it and choose Pin to Start or Pin to taskbar.")
	return 0
}
