package bridge

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"
)

type boundServer struct {
	srv      *http.Server
	listener net.Listener
	name     string
}

func server(addr string, h http.Handler) *http.Server {
	return &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 45 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 128 << 10}
}

// Check validates local configuration and that TLS/CA files are readable.
// It does not contact Teleport, Dex, or bind any network sockets.
func Check(c Config) error {
	if e := c.Validate(); e != nil {
		return e
	}
	for _, l := range []Listener{c.Listeners.Application, c.Listeners.Backchannel.Listener} {
		if _, e := loadTLS(l); e != nil {
			return e
		}
	}
	for _, p := range []string{c.Upstream.CAFile, c.Authentication.JWT.CAFile} {
		t, e := transportWithCA(p)
		if e != nil {
			return e
		}
		t.CloseIdleConnections()
	}
	return nil
}
func Run(ctx context.Context, c Config, version string, log *slog.Logger) error {
	if e := Check(c); e != nil {
		return e
	}
	b, e := New(c, version, log)
	if e != nil {
		return e
	}
	defer b.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Initial retrieval may fail; serve fail-closed 503 until keys load.
	if e = b.Refresh(ctx); e != nil {
		log.Warn("startup JWKS unavailable; authentication will fail closed")
	}
	go b.RunRefresh(ctx)
	var servers []boundServer
	defer func() {
		for _, s := range servers {
			s.listener.Close()
		}
	}()
	for _, x := range []struct {
		name string
		l    Listener
		h    http.Handler
	}{
		{"application", c.Listeners.Application, b.ApplicationHandler()},
		{"backchannel", c.Listeners.Backchannel.Listener, b.BackchannelHandler()},
	} {
		t, e := loadTLS(x.l)
		if e != nil {
			return e
		}
		s := server(x.l.Address, x.h)
		s.TLSConfig = t
		// ServeTLS will configure HTTP/2 and wrap the bound socket in TLS.
		ln, e := net.Listen("tcp", x.l.Address)
		if e != nil {
			return fmt.Errorf("bind %s: %w", x.name, e)
		}
		servers = append(servers, boundServer{s, ln, x.name})
	}
	ln, e := net.Listen("tcp", c.Metrics.Address)
	if e != nil {
		return fmt.Errorf("bind monitoring: %w", e)
	}
	servers = append(servers, boundServer{server(c.Metrics.Address, b.MonitoringHandler()), ln, "monitoring"})
	errs := make(chan error, len(servers))
	var wg sync.WaitGroup
	for _, x := range servers {
		wg.Add(1)
		go func(x boundServer) {
			defer wg.Done()
			log.Info("listener started", "listener", x.name, "address", x.listener.Addr().String())
			var e error
			if x.srv.TLSConfig != nil && len(x.srv.TLSConfig.Certificates) > 0 {
				x.srv.TLSConfig.MinVersion = tls.VersionTLS12
				e = x.srv.ServeTLS(x.listener, "", "")
			} else {
				e = x.srv.Serve(x.listener)
			}
			if e != nil && !errors.Is(e, http.ErrServerClosed) {
				errs <- fmt.Errorf("%s listener: %w", x.name, e)
			}
		}(x)
	}
	var result error
	select {
	case <-ctx.Done():
	case result = <-errs:
	}
	cancel()
	shutdown, stop := context.WithTimeout(context.Background(), 15*time.Second)
	defer stop()
	var drain sync.WaitGroup
	for _, x := range servers {
		drain.Add(1)
		go func(x boundServer) {
			defer drain.Done()
			if e := x.srv.Shutdown(shutdown); e != nil {
				x.srv.Close()
			}
		}(x)
	}
	drain.Wait()
	wg.Wait()
	log.Info("shutdown complete")
	return result
}
