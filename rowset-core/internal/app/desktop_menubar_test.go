package app

import "testing"

func TestMenuBarBundle(t *testing.T) {
	for executable, want := range map[string]string{
		"/Applications/Rowset Studio.app/Contents/Resources/rowset": "/Applications/Rowset Studio.app",
		"/opt/homebrew/Cellar/rowset/0.1.18/bin/rowset":             "",
		"/tmp/rowset/Contents/Resources/rowset":                     "",
	} {
		if got := menuBarBundle(executable); got != want {
			t.Errorf("%s: %q, want %q", executable, got, want)
		}
	}
}
