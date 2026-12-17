// Command pubg-map serves the built pubg-map site.
//
//	pubg-map [serve] [flags]   run the server (the default command)
//	pubg-map healthcheck       exit 0 if the local server answers /healthz (for Docker HEALTHCHECK)
//
// Flags: -listen (env LISTEN, default :8080) and, for serve, -root (env WEB_DIR,
// default web/dist), the directory with the built site and its tiles.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/adzpm/pubg-map/internal/server"
)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "pubg-map:", err)
		os.Exit(1)
	}
}

const (
	cmdServe       = "serve"
	cmdHealthcheck = "healthcheck"
)

var (
	errUsage     = errors.New("unexpected argument (commands: serve, healthcheck)")
	errUnhealthy = errors.New("unhealthy")
)

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	cmd := cmdServe
	if len(args) > 0 && (args[0] == cmdServe || args[0] == cmdHealthcheck) {
		cmd, args = args[0], args[1:]
	}

	fs := flag.NewFlagSet("pubg-map "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	listen := fs.String("listen", envOr("LISTEN", ":8080"), "address to listen on (env LISTEN)")

	var root *string
	if cmd == cmdServe {
		root = fs.String("root", envOr("WEB_DIR", "web/dist"), "directory with the built site (env WEB_DIR)")
	}

	if err := fs.Parse(args); err != nil {
		return err
	}

	if fs.NArg() > 0 {
		return fmt.Errorf("%w: %q", errUsage, fs.Arg(0))
	}

	if cmd == cmdHealthcheck {
		return healthcheck(ctx, *listen)
	}

	// SIGTERM is how Kubernetes and Docker stop the container: shut down gracefully.
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	return serve(ctx, *listen, *root, stdout, slog.New(slog.NewTextHandler(stderr, nil)), shutdownGrace)
}

func envOr(name, fallback string) string {
	if v, ok := os.LookupEnv(name); ok && v != "" {
		return v
	}

	return fallback
}

const (
	// shutdownGrace is how long requests in flight get to finish after SIGTERM;
	// Kubernetes waits 30 s by default before it kills the container.
	shutdownGrace = 10 * time.Second

	// A client gets 10 s to send its request headers and 30 s for the whole request.
	readHeaderTimeout = 10 * time.Second
	readTimeout       = 30 * time.Second
	// The largest file is a few hundred kilobytes: a minute is plenty even on a bad line.
	writeTimeout = 60 * time.Second
	// nginx's keepalive_timeout.
	idleTimeout = 65 * time.Second
	// nginx took headers of up to 4 x 8 KiB and a request line of up to 8 KiB; the
	// handler answers 414 above that (server.requestLineTooLong), so the line must
	// get through to it.
	maxHeaderBytes = 32 << 10

	healthcheckTimeout = 3 * time.Second
)

// serve runs the server until ctx is cancelled, then gives the requests in
// flight grace to finish.
func serve(ctx context.Context, listen, root string, accessLog io.Writer, log *slog.Logger, grace time.Duration) error {
	site, err := server.New(root, accessLog)
	if err != nil {
		return err
	}
	defer site.Close()

	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", listen)
	if err != nil {
		return err
	}

	srv := httpServer(site)

	log.Info("listening", "addr", ln.Addr().String(), "root", root)

	errc := make(chan error, 1)

	go func() { errc <- srv.Serve(ln) }()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}

	log.Info("shutting down")

	// ctx is cancelled already; keep its values but give requests in flight time to finish
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), grace)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		if !errors.Is(err, context.DeadlineExceeded) {
			return err
		}

		// A connection still busy when the grace is over (a slow download, a client
		// that never finishes its request) is cut: stopping is what SIGTERM asked
		// for, so this is a clean exit, not a failure.
		log.Warn("shutdown grace is over, closing the connections still open")

		_ = srv.Close()
	}

	if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
		return err
	}

	return nil
}

// httpServer is the server with its limits on what one client may take of it.
func httpServer(h http.Handler) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
	}
}

// healthcheck lets the image check itself without a shell or wget in it.
func healthcheck(ctx context.Context, listen string) error {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return err
	}

	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}

	ctx, cancel := context.WithTimeout(ctx, healthcheckTimeout)
	defer cancel()

	//nolint:gosec // G704: the address is the server's own -listen flag, on loopback
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"http://"+net.JoinHostPort(host, port)+"/healthz", http.NoBody)
	if err != nil {
		return err
	}

	res, err := http.DefaultClient.Do(req) //nolint:gosec // G704: see above
	if err != nil {
		return err
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: /healthz answered %s", errUnhealthy, res.Status)
	}

	return nil
}
