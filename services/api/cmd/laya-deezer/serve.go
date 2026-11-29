package main

import (
	"context"
	"flag"
	"fmt"
	"github.com/snehilshah/laya/services/api/internal/appdir"
	"io"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/snehilshah/laya/services/api/internal/logx"
	"github.com/snehilshah/laya/services/api/internal/serve"
)

func runServe() error {
	addr := flag.String("addr", defaultServeAddr(), "listen address (Cloud Run sets PORT)")
	logLevel := flag.String("log", "info", "log level: error | warn | info | debug")
	flag.Usage = serveUsage
	flag.Parse()

	logFile, logPath, err := logx.OpenLogFileFor(appdir.Name)
	if err != nil {
		return fmt.Errorf("open log file: %w", err)
	}
	defer logFile.Close()
	log := logx.NewWithWriter(parseLevel(*logLevel), io.MultiWriter(os.Stderr, logFile))
	log.Infof("laya serve (deezer): listening on %s (logs: %s)", *addr, logPath)

	mux := http.NewServeMux()
	(&serve.DeemixHandlers{Log: log}).Register(mux)
	mux.HandleFunc("/api/health", serve.Health)

	srv := &http.Server{
		Addr:              *addr,
		Handler:           serve.EnableCORS(serve.Recover(mux)),
		ReadHeaderTimeout: 15 * time.Second,
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	errc := make(chan error, 1)
	go func() {
		errc <- srv.ListenAndServe()
	}()
	select {
	case <-ctx.Done():
		shutdown, c := context.WithTimeout(context.Background(), 5*time.Second)
		defer c()
		_ = srv.Shutdown(shutdown)
		return nil
	case err := <-errc:
		if err == http.ErrServerClosed {
			return nil
		}
		return err
	}
}

func defaultServeAddr() string {
	if p := os.Getenv("PORT"); p != "" {
		return ":" + p
	}
	return ":8081"
}

func serveUsage() {
	fmt.Fprintf(os.Stderr, `laya-deezer serve - HTTP API for the Deezer side of Laya

USAGE
  laya-deezer serve [-addr :8081] [-log info]

ENDPOINTS
  GET  /api/health
  GET  /api/deemix/me
  GET  /api/deemix/search?q=&type=&limit=
  POST /api/deemix/download   body: {url, format, lyrics, realtime}

HEADERS (every Deezer call)
  X-Deemix-ARL              user's Deezer ARL cookie

FLAGS
`)
	flag.PrintDefaults()
}
