// Command p1server is the cloud job queue of the P1 labels: one static binary that renders
// labels queued by clients and hands the finished jobs to the ESP32 BLE relay.
// See deploy/README.md.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/crypto/acme/autocert"

	"p1labelstudio/internal/server"

	_ "time/tzdata" // P1_TIMEZONE works in a minimal container image
)

func newHTTPServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
}

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)
	cfg, err := server.ParseConfig(os.Getenv)
	if err != nil {
		log.Fatalf("configuration: %v", err)
	}
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		log.Fatalf("data directory: %v", err)
	}
	st, err := server.OpenStore(filepath.Join(cfg.DataDir, "p1server.db"))
	if err != nil {
		log.Fatalf("%v", err)
	}
	defer st.Close()
	srv, err := server.New(cfg, st)
	if err != nil {
		log.Fatalf("%v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go srv.RunMaintenance(ctx)

	var servers []*http.Server
	errc := make(chan error, 2)
	if cfg.Domain != "" {
		m := &autocert.Manager{
			Prompt:     autocert.AcceptTOS,
			HostPolicy: autocert.HostWhitelist(cfg.Domain),
			Cache:      autocert.DirCache(filepath.Join(cfg.DataDir, "certs")),
		}
		https := newHTTPServer(":443", srv.Handler())
		https.TLSConfig = m.TLSConfig()
		https.TLSConfig.MinVersion = tls.VersionTLS12
		redirect := newHTTPServer(":80", m.HTTPHandler(nil)) // HTTP-01 challenge, then redirect to https
		servers = []*http.Server{https, redirect}
		log.Printf("serving https://%s (certificates in %s), challenge and redirect on :80", cfg.Domain, filepath.Join(cfg.DataDir, "certs"))
		go func() { errc <- https.ListenAndServeTLS("", "") }()
		go func() { errc <- redirect.ListenAndServe() }()
	} else {
		log.Printf("WARNING: P1_DOMAIN is not set: serving plain HTTP on %s. Run this only behind a reverse proxy that terminates TLS; tokens travel in clear text otherwise.", cfg.Addr)
		plain := newHTTPServer(cfg.Addr, srv.Handler())
		servers = []*http.Server{plain}
		go func() { errc <- plain.ListenAndServe() }()
	}
	log.Printf("%d printer(s), %d client(s), ack timeout %s", len(cfg.PrinterTokens), len(cfg.ClientTokens), cfg.AckTimeout)

	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server: %v", err)
		}
	case <-ctx.Done():
		log.Printf("stopping")
	}
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, s := range servers {
		_ = s.Shutdown(shutCtx)
	}
}
