package main

import (
	"context"
	"flag"
	"fmt"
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

	logFile, logPath, err := logx.OpenLogFile()
	if err != nil {
		return fmt.Errorf("open log file: %w", err)
	}
	defer logFile.Close()
	log := logx.NewWithWriter(parseLevel(*logLevel), io.MultiWriter(os.Stderr, logFile))
	log.Infof("laya serve (spotify): listening on %s (logs: %s)", *addr, logPath)

	mux := http.NewServeMux()
	(&serve.SpotifyHandlers{Log: log}).Register(mux)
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
	return ":8080"
}

func serveUsage() {
	fmt.Fprintf(os.Stderr, `laya-spotify serve - HTTP API for the Spotify side of Laya

USAGE
  laya-spotify serve [-addr :8080] [-log info]

ENDPOINTS
  GET  /api/health
  GET  /api/spotify/me
  GET  /api/spotify/search?q=&type=&limit=
  POST /api/spotify/download   body: {url, format, bitrate, lyrics, realtime}

HEADERS (every Spotify call)
  X-Spotify-Username        opaque username from credentials.json
  X-Spotify-Creds           base64-encoded credentials.json data blob
  X-Spotify-Device-ID       40-char hex device id from credentials.json
  X-Spotify-Client-ID       user's Spotify Developer App client id

FLAGS
`)
	flag.PrintDefaults()
}
