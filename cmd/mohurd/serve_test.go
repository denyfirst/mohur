package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// steps records what serve did, in order.
type steps struct {
	mu  sync.Mutex
	got []string
}

func (s *steps) add(step string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.got = append(s.got, step)
}

func (s *steps) list() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.got)
}

// fakeServer is the Mohur server as serve sees it.
type fakeServer struct{ steps *steps }

func (f fakeServer) Stop() { f.steps.add("stop") }
func (f fakeServer) Wait() { f.steps.add("wait") }

func serveTest(t *testing.T, h http.Handler, tasks ...func(context.Context)) (url string, cancel func(), served <-chan error, s *steps) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s = &steps{}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	errc := make(chan error, 1)
	go func() {
		errc <- serve(ctx, httpServer(h, nil, slog.New(slog.DiscardHandler)), ln, fakeServer{s}, tasks...)
	}()
	return "http://" + ln.Addr().String(), cancel, errc, s
}

func returned(t *testing.T, served <-chan error, within time.Duration) {
	t.Helper()
	select {
	case err := <-served:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(within):
		t.Fatalf("serve did not return within %v", within)
	}
}

// C82: once told to stop, serve answers the requests that wait at once, lets
// its tasks end, then waits for the server's requests and the work they
// started, and returns only after all of it, so the database can close.
func TestServeWaitsForItsTasksAndTheServer(t *testing.T) {
	var s *steps
	task := func(ctx context.Context) {
		<-ctx.Done()
		time.Sleep(200 * time.Millisecond)
		s.add("task ended")
	}
	url, cancel, served, s := serveTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}), task)
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("served %d", resp.StatusCode)
	}
	cancel()
	returned(t, served, 5*time.Second)
	if got := s.list(); !slices.Equal(got, []string{"stop", "task ended", "wait"}) {
		t.Fatalf("steps: %v", got)
	}
	if _, err := http.Get(url); err == nil {
		t.Fatal("served after it stopped")
	}
}

// C82: a request still running when the grace ends is cut, so a stop takes
// a bounded time.
func TestServeCutsARequestThatOutlastsTheGrace(t *testing.T) {
	was := shutdownGrace
	shutdownGrace = 200 * time.Millisecond
	t.Cleanup(func() { shutdownGrace = was })
	inside := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	url, cancel, served, _ := serveTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(inside)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	answer := make(chan error, 1)
	go func() {
		resp, err := http.Get(url)
		if err == nil {
			_ = resp.Body.Close()
		}
		answer <- err
	}()
	<-inside
	start := time.Now()
	cancel()
	returned(t, served, 5*time.Second)
	select {
	case err := <-answer:
		if err == nil {
			t.Fatal("the request was answered, not cut")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the request was not cut")
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("the stop took %v", took)
	}
}

// S21: mohurd's HTTP server bounds a handshake and headers, starts each
// request with deadlines the server then moves, and limits HTTP/2 streams.
func TestTheHTTPServerHasDeadlines(t *testing.T) {
	hs := httpServer(http.NotFoundHandler(), nil, slog.New(slog.DiscardHandler))
	if hs.ReadHeaderTimeout != 10*time.Second || hs.ReadTimeout != 30*time.Second || hs.WriteTimeout != 60*time.Second ||
		hs.IdleTimeout != 2*time.Minute || hs.MaxHeaderBytes != 16<<10 || hs.HTTP2 == nil || hs.HTTP2.MaxConcurrentStreams != 32 {
		t.Fatalf("%+v", hs)
	}
}

// Go frees memory sooner once its heap nears three quarters of what the
// service may use, unless GOMEMLIMIT says otherwise.
func TestMemoryIsLimitedBelowWhatTheServiceMayUse(t *testing.T) {
	was := debug.SetMemoryLimit(-1)
	defer debug.SetMemoryLimit(was)
	unit, err := os.ReadFile("../../scripts/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(unit), "\nMemoryMax=1G\n") || memoryLimit != 3*(1<<30)/4 {
		t.Fatalf("a limit of %d beside what scripts/install.sh gives the service", memoryLimit)
	}
	t.Setenv("GOMEMLIMIT", "")
	limitMemory()
	if got := debug.SetMemoryLimit(-1); got != memoryLimit {
		t.Fatalf("the limit is %d", got)
	}
	debug.SetMemoryLimit(123 << 20)
	t.Setenv("GOMEMLIMIT", "123MiB")
	limitMemory()
	if got := debug.SetMemoryLimit(-1); got != 123<<20 {
		t.Fatalf("the admin's limit became %d", got)
	}
}
