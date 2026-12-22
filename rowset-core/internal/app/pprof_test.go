package app

import (
	"strings"
	"testing"
)

func TestProfilingStaysOnLoopback(t *testing.T) {
	t.Setenv("ROWSET_PPROF_ADDR", "0.0.0.0:6060")
	if _, err := startProfiling(); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("a public profiler address was accepted: %v", err)
	}
	t.Setenv("ROWSET_PPROF_ADDR", "")
	stop, err := startProfiling()
	if err != nil {
		t.Fatal(err)
	}
	stop()
	t.Setenv("ROWSET_PPROF_ADDR", "127.0.0.1:0")
	if stop, err = startProfiling(); err != nil {
		t.Fatal(err)
	}
	stop()
}
