package app

import (
	"fmt"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"time"
)

// startProfiling serves Go's profiler when ROWSET_PPROF_ADDR names a
// loopback address, such as 127.0.0.1:6060, for measuring memory and CPU
// while reproducing a problem. It is off unless set, never on a shared
// interface, and on its own listener, so the profiler is not reachable
// through Studio's origin or its authentication.
func startProfiling() (func(), error) {
	address := os.Getenv("ROWSET_PPROF_ADDR")
	if address == "" {
		return func() {}, nil
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("ROWSET_PPROF_ADDR: %w", err)
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return nil, fmt.Errorf("ROWSET_PPROF_ADDR must be a loopback address such as 127.0.0.1:6060, not %s", address)
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, fmt.Errorf("ROWSET_PPROF_ADDR: %w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = server.Serve(listener) }()
	fmt.Fprintf(os.Stderr, "Rowset: profiler on http://%s/debug/pprof/\n", listener.Addr())
	return func() { _ = server.Close() }, nil
}
