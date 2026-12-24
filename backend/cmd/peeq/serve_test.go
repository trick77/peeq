package main

import (
	"context"
	"net"
	"net/http"
	"testing"

	"github.com/trick77/peeq/internal/faulttest"
	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/ship/kit/waittest"
)

// "started" means the port is ours: a taken one returns its error without it.
func TestServe_logsStartedOnlyOnceBound(t *testing.T) {
	logs := faulttest.CaptureDefault(t)
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := taken.Addr().String()

	if err := serve(t.Context(), httpx.NewServer(addr, http.NotFoundHandler())); err == nil {
		t.Error("serving on a taken port returned no error")
	}
	if logs.Has("started") {
		t.Errorf("a taken port logged started:\n%s", logs)
	}
	_ = taken.Close()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- serve(ctx, httpx.NewServer("127.0.0.1:0", http.NotFoundHandler())) }()
	waittest.For(t, "the started line", func() bool { return logs.Has("started", "addr", "127.0.0.1:0") })
	cancel()
	if err := waittest.Recv(t, "serve returned", done); err != nil {
		t.Errorf("serve: %v", err)
	}
}
