// Command newsfeed is a self-hosted, edition-based personal feed reader.
//
//	newsfeed                 serve (default)
//	newsfeed admin enroll    print a one-time link to register a passkey
//	newsfeed healthcheck     exit 0 if the local server answers /healthz
//	newsfeed version
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/jacksonbarr1/newsfeed/internal/auth"
	"github.com/jacksonbarr1/newsfeed/internal/collector"
	"github.com/jacksonbarr1/newsfeed/internal/db"
	"github.com/jacksonbarr1/newsfeed/internal/scheduler"
	"github.com/jacksonbarr1/newsfeed/internal/seed"
	"github.com/jacksonbarr1/newsfeed/internal/web"
)

var version = "dev"

type config struct {
	Origin string // public origin, e.g. https://newsfeed.darkestnode.net
	Addr   string
	Data   string
	Seed   string
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func loadConfig() config {
	return config{
		Origin: strings.TrimRight(env("NEWSFEED_ORIGIN", "http://localhost:8080"), "/"),
		Addr:   env("NEWSFEED_ADDR", ":8080"),
		Data:   env("NEWSFEED_DATA", "/data"),
		Seed:   env("NEWSFEED_SEED", ""),
	}
}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	args := os.Args[1:]
	cmd := "serve"
	if len(args) > 0 {
		cmd = args[0]
	}
	var err error
	switch cmd {
	case "serve":
		err = serve(log)
	case "admin":
		if len(args) > 1 && args[1] == "enroll" {
			err = enroll()
		} else {
			err = errors.New("usage: newsfeed admin enroll")
		}
	case "healthcheck":
		err = healthcheck()
	case "version", "-v", "--version":
		fmt.Println(version)
	default:
		err = fmt.Errorf("unknown command %q", cmd)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "newsfeed:", err)
		os.Exit(1)
	}
}

func openDB(cfg config) (*auth.Service, func(), error) {
	if err := os.MkdirAll(cfg.Data, 0o700); err != nil {
		return nil, nil, err
	}
	d, err := db.Open(filepath.Join(cfg.Data, "newsfeed.db"))
	if err != nil {
		return nil, nil, err
	}
	a, err := auth.New(d, cfg.Origin)
	if err != nil {
		d.Close()
		return nil, nil, err
	}
	return a, func() { d.Close() }, nil
}

func enroll() error {
	cfg := loadConfig()
	a, closeDB, err := openDB(cfg)
	if err != nil {
		return err
	}
	defer closeDB()
	tok, err := a.CreateEnrollToken()
	if err != nil {
		return err
	}
	fmt.Printf("Open within %s to register a passkey (works once):\n%s/enroll?token=%s\n", auth.EnrollTTL, cfg.Origin, tok)
	return nil
}

func healthcheck() error {
	cfg := loadConfig()
	_, port, err := net.SplitHostPort(cfg.Addr)
	if err != nil {
		return err
	}
	c := http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://127.0.0.1:" + port + "/healthz")
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}

func serve(log *slog.Logger) error {
	cfg := loadConfig()
	a, closeDB, err := openDB(cfg)
	if err != nil {
		return err
	}
	defer closeDB()
	d := a.DB
	log.Info("starting", "version", version, "origin", cfg.Origin, "addr", cfg.Addr)

	if cfg.Seed != "" {
		var n int
		d.QueryRow(`SELECT COUNT(*) FROM sources`).Scan(&n)
		if n == 0 {
			if err := importSeed(d, cfg.Seed, log); err != nil {
				log.Error("seed import failed", "file", cfg.Seed, "err", err)
			}
		}
	}
	if !a.HasCredentials() {
		tok, err := a.CreateEnrollToken()
		if err != nil {
			return err
		}
		log.Warn("no passkey registered yet: open this link to enroll (valid 24h, works once)",
			"url", cfg.Origin+"/enroll?token="+tok)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	col := collector.New(d, log)
	go col.Run(ctx)
	go scheduler.Run(ctx, d, log, col.Ready())

	srv, err := web.New(d, a, log, version)
	if err != nil {
		return err
	}
	srv.Fetch = col.FetchOne
	hs := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	errc := make(chan error, 1)
	go func() { errc <- hs.ListenAndServe() }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return hs.Shutdown(sctx)
}

func importSeed(d *sql.DB, path string, log *slog.Logger) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var f seed.File
	if err := json.Unmarshal(b, &f); err != nil {
		return err
	}
	summary, err := seed.Import(d, f)
	if err != nil {
		return err
	}
	log.Info("seed imported", "file", path, "summary", summary)
	return nil
}
