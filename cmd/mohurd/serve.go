package main

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"runtime/debug"
	"sync"
	"time"
)

// httpServer is mohurd's HTTP server. A TLS handshake and a request's
// headers have 10 seconds; ReadTimeout and WriteTimeout are only where a
// request starts, as the server sets each request's deadlines from the
// bytes it moved (S21). A connection carries 32 requests at once over
// HTTP/2.
func httpServer(h http.Handler, tlsConfig *tls.Config, log *slog.Logger) *http.Server {
	return &http.Server{
		Handler:           h,
		TLSConfig:         tlsConfig,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
		HTTP2:             &http.HTTP2Config{MaxConcurrentStreams: 32},
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelDebug),
	}
}

// memoryLimit is where Go begins to free memory sooner instead of letting
// its heap grow, below the 1 GB the service may use (MemoryMax in
// scripts/install.sh).
const memoryLimit = 768 << 20

// limitMemory sets memoryLimit, unless GOMEMLIMIT sets another.
func limitMemory() {
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(memoryLimit)
	}
}

// shutdownGrace is how long the requests under way may run once mohurd is
// told to stop; systemd waits 90 seconds in all (C82).
var shutdownGrace = 30 * time.Second

// stopper is what serve needs of the Mohur server: Stop answers the requests
// that wait at once, and Wait waits for the requests still being handled and
// the work they started.
type stopper interface {
	Stop()
	Wait()
}

// serve answers on ln until ctx ends, with tasks running beside it. Then the
// requests under way get shutdownGrace to end and the rest are cut, and serve
// returns only once every request and every task has ended, so the database
// can close (C82).
func serve(ctx context.Context, hs *http.Server, ln net.Listener, srv stopper, tasks ...func(context.Context)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var work sync.WaitGroup
	for _, task := range tasks {
		work.Add(1)
		go func() {
			defer work.Done()
			task(ctx)
		}()
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		srv.Stop()
		// ctx has ended: the grace keeps its values, not its end.
		shut, done := context.WithTimeout(context.WithoutCancel(ctx), shutdownGrace)
		defer done()
		if hs.Shutdown(shut) != nil {
			_ = hs.Close()
		}
	}()
	var err error
	if hs.TLSConfig != nil {
		err = hs.ServeTLS(ln, "", "")
	} else {
		err = hs.Serve(ln)
	}
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	cancel()
	<-stopped
	work.Wait()
	srv.Wait()
	return err
}
