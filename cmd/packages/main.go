// Command packages fetches Python packages for people's code, which has no internet.
// It runs twice, in two containers: "packages fetch" does the work and has no way
// out, and "packages gateway" is its only way to the package source.
package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/occupysaas/datawell/internal/outbound"
	"github.com/occupysaas/datawell/internal/packages"
)

func main() {
	if err := run(); err != nil {
		slog.Error("the package service stopped", "error", err)
		os.Exit(1)
	}
}

func setting(name, usual string) string {
	if value := os.Getenv("DATAWELL_PACKAGES_" + name); value != "" {
		return value
	}
	return usual
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if len(os.Args) != 2 {
		return errors.New("usage: packages fetch|gateway")
	}
	var listener net.Listener
	var handler http.Handler
	switch os.Args[1] {
	case "gateway":
		networks, err := outbound.ReadNetworks(setting("NETWORKS", ""))
		if err != nil {
			return fmt.Errorf("DATAWELL_PACKAGES_NETWORKS: %w", err)
		}
		if listener, err = net.Listen("tcp", setting("ADDR", ":3128")); err != nil {
			return err
		}
		hosts := strings.FieldsFunc(strings.ToLower(setting("HOSTS", "pypi.org:443,files.pythonhosted.org:443")), func(r rune) bool { return r == ',' || r == ' ' })
		if handler, err = packages.NewGateway(hosts, networks); err != nil {
			return fmt.Errorf("DATAWELL_PACKAGES_HOSTS: %w", err)
		}
	case "fetch":
		store, err := open(ctx)
		if err != nil {
			return err
		}
		path := setting("SOCKET", "/run/datawell-packages/packages.sock")
		// Left behind if the program was killed.
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if listener, err = net.Listen("unix", path); err != nil {
			return err
		}
		// The server runs as another user. Only these two containers have the folder.
		if err := os.Chmod(path, 0o666); err != nil {
			return err
		}
		handler = store.Handler()
	default:
		return errors.New("usage: packages fetch|gateway")
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 64 << 10}
	go func() {
		<-ctx.Done()
		_ = server.Close()
	}()
	slog.Info("the package service is ready", "part", os.Args[1])
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func open(ctx context.Context) (*packages.Store, error) {
	megabytes := func(name, usual string) (int64, error) {
		n, err := strconv.ParseInt(setting(name, usual), 10, 64)
		if err != nil || n < 1 || n > 1<<30 {
			return 0, fmt.Errorf("DATAWELL_PACKAGES_%s has to be a number of MB", name)
		}
		return n << 20, nil
	}
	most, err := megabytes("SPACE", "20480")
	if err != nil {
		return nil, err
	}
	one, err := megabytes("SET", "5120")
	if err != nil {
		return nil, err
	}
	if most < 2*one {
		return nil, errors.New("DATAWELL_PACKAGES_SPACE has to be at least twice DATAWELL_PACKAGES_SET, because downloads need room too")
	}
	spare, err := megabytes("SPARE", "2048")
	if err != nil {
		return nil, err
	}
	python := setting("PYTHON", "/opt/python/python3")
	// -I: nothing from a folder or a setting is loaded.
	version, err := exec.CommandContext(ctx, python, "-I", "-c", "import sys; print(sys.implementation.cache_tag, sys.version_info[:3])").Output()
	if err != nil {
		return nil, fmt.Errorf("asking %s for its version: %w", python, err)
	}
	// The image for Spark is built on Ubuntu 22.04, which has version 2.35 of the C
	// library. This one has a newer system, so it can't go by its own.
	system, ok := map[string]string{"amd64": "x86_64-manylinux_2_35", "arm64": "aarch64-manylinux_2_35"}[runtime.GOARCH]
	if !ok {
		return nil, fmt.Errorf("packages can't be fetched for %s", runtime.GOARCH)
	}
	s := &packages.Store{
		Folder: setting("FOLDER", "/packages"), UV: setting("UV", "/usr/local/bin/uv"), Python: python,
		Target: strings.TrimSpace(string(version)) + " " + system, System: system,
		Gateway: setting("GATEWAY", "packages-gateway:3128"), Most: most, MostSet: one, Spare: uint64(spare),
	}
	return s, s.Open()
}
