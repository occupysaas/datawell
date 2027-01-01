// Command runner starts the environments in which people's code runs. It is the
// only part of DataWell with access to Docker. docs/user-code.md has the rules.
package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/occupysaas/datawell/internal/runner"
)

func main() {
	if err := run(); err != nil {
		slog.Error("the runner stopped", "error", err)
		os.Exit(1)
	}
}

func setting(name, usual string) string {
	if value := os.Getenv("DATAWELL_RUNNER_" + name); value != "" {
		return value
	}
	return usual
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	addresses, err := netip.ParsePrefix(setting("RANGE", "10.213.0.0/16"))
	if err != nil {
		return fmt.Errorf("DATAWELL_RUNNER_RANGE: %w", err)
	}
	most, err := strconv.Atoi(setting("MAX", "10"))
	if err != nil {
		return fmt.Errorf("DATAWELL_RUNNER_MAX: %w", err)
	}
	memory, err := strconv.ParseInt(setting("MEMORY", "0"), 10, 64)
	if err != nil {
		return fmt.Errorf("DATAWELL_RUNNER_MEMORY, in MB: %w", err)
	}
	r, err := runner.New(ctx, runner.Config{
		Docker:         setting("DOCKER", "/var/run/docker.sock"),
		Install:        setting("INSTALL", "main"),
		Image:          setting("IMAGE", ""),
		Runtime:        setting("RUNTIME", ""),
		Range:          addresses,
		Max:            most,
		Memory:         memory,
		Packages:       setting("PACKAGES", ""),
		PackagesFolder: setting("PACKAGES_FOLDER", ""),
	})
	if err != nil {
		return err
	}

	path := setting("SOCKET", "/run/datawell/runner.sock")
	// Left behind if the runner was killed.
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	// The server runs as another user. Only these two containers have the folder.
	if err := os.Chmod(path, 0o666); err != nil {
		return err
	}
	server := &http.Server{Handler: r.Handler(), ReadHeaderTimeout: 10 * time.Second,
		// Connections to Spark don't have these. They have limits of their own.
		ReadTimeout: 30 * time.Second, WriteTimeout: 2 * time.Minute, IdleTimeout: time.Minute}
	go func() {
		for {
			if err := r.Tidy(ctx); err != nil && ctx.Err() == nil {
				slog.Error("tidying up failed", "error", err)
			}
			select {
			case <-ctx.Done():
				// Environments go on. The next runner finds them again.
				_ = server.Close()
				return
			case <-time.After(5 * time.Second):
			}
		}
	}()
	go func() {
		for ctx.Err() == nil {
			if err := r.Empty(); err != nil {
				slog.Error("removing old packages failed", "error", err)
			}
			select {
			case <-ctx.Done():
			case <-time.After(5 * time.Second):
			}
		}
	}()
	slog.Info("the runner is ready", "socket", path)
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
