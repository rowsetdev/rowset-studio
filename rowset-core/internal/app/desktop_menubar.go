package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// showMenuBarApp starts the macOS app this executable is part of, so the
// menu-bar icon is there however Rowset was started: opened as an app, or
// with `rowset open` in a terminal. The app sets ROWSET_MENU_BAR when it runs
// this command itself. An icon that cannot start stops nothing.
func showMenuBarApp() {
	if runtime.GOOS != "darwin" || os.Getenv("ROWSET_MENU_BAR") != "" {
		return
	}
	executable, err := os.Executable()
	if err != nil {
		return
	}
	if resolved, err := filepath.EvalSymlinks(executable); err == nil {
		executable = resolved
	}
	bundle := menuBarBundle(executable)
	if bundle == "" {
		return
	}
	args := []string{"-g", "-a", bundle}
	if directory := os.Getenv("ROWSET_DESKTOP_DIR"); directory != "" {
		args = append(args, "--env", "ROWSET_DESKTOP_DIR="+directory)
	}
	_ = exec.Command("/usr/bin/open", append(args, "--args", "--icon-only")...).Run()
}

// menuBarBundle is the .app holding the executable, or "" outside one, as in
// a Homebrew or source installation.
func menuBarBundle(executable string) string {
	bundle, ok := strings.CutSuffix(executable, "/Contents/Resources/rowset")
	if !ok || !strings.HasSuffix(bundle, ".app") {
		return ""
	}
	return bundle
}
