package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"

	"teleport-jwt-proxy/internal/bridge"
)

var version = "dev"

func versionInfo(v string) string {
	if v != "dev" && !strings.HasPrefix(v, "v") {
		v = "v" + v
	}
	return fmt.Sprintf("teleport-jwt-proxy Version: %s\nGo Version: %s\nGo OS/ARch:  %s %s",
		v, runtime.Version(), runtime.GOOS, runtime.GOARCH)
}

func main() {
	config := flag.String("config", "/etc/teleport-jwt-proxy/config.yaml", "configuration file")
	check := flag.Bool("check-config", false, "validate configuration and TLS/CA files without starting listeners")
	probe := flag.String("probe", "", "check healthz or readyz on the configured loopback monitoring listener and exit")
	showVersion := flag.Bool("version", false, "print proxy version, Go version and target platform")
	flag.Parse()
	if *showVersion {
		fmt.Println(versionInfo(version))
		return
	}
	c, e := bridge.LoadConfig(*config)
	if e != nil {
		fmt.Fprintln(os.Stderr, "configuration error:", e)
		os.Exit(1)
	}
	if *probe != "" {
		if e = bridge.Probe(c.Metrics.Address, *probe); e != nil {
			fmt.Fprintln(os.Stderr, e)
			os.Exit(1)
		}
		return
	}
	if *check {
		if e = bridge.Check(c); e != nil {
			fmt.Fprintln(os.Stderr, "configuration error:", e)
			os.Exit(1)
		}
		fmt.Println("configuration valid")
		return
	}
	var level slog.Level
	if e = level.UnmarshalText([]byte(strings.ToUpper(c.Logging.Level))); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
	opts := &slog.HandlerOptions{Level: level}
	var handler slog.Handler = slog.NewJSONHandler(os.Stderr, opts)
	if c.Logging.Format == "text" {
		handler = slog.NewTextHandler(os.Stderr, opts)
	}
	log := slog.New(handler)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if e = bridge.Run(ctx, c, version, log); e != nil {
		log.Error("service failed", "error", e)
		os.Exit(1)
	}
}
