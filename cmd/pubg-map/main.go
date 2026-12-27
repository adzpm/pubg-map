// Command pubg-map serves the built pubg-map site.
//
//	pubg-map [serve] [flags]   run the server (the default command)
//	pubg-map healthcheck       exit 0 if the local server answers /healthz (for Docker HEALTHCHECK)
//
// Flags: -listen (env LISTEN, default :8080) and, for serve, -root (env WEB_DIR,
// default web/dist), the directory with the built site and its tiles,
// -max-conns (env MAX_CONNS, default 256), how many connections are served at
// once (0: no cap), and -health-listen (env HEALTH_LISTEN, default :8081), the
// address of the liveness listener, which answers only /healthz and is outside
// the cap.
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
	"strconv"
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
	errMaxConns  = errors.New("max-conns must be 0 (no cap) or more")
)

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	cmd := cmdServe
	if len(args) > 0 && (args[0] == cmdServe || args[0] == cmdHealthcheck) {
		cmd, args = args[0], args[1:]
	}

	fs := flag.NewFlagSet("pubg-map "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	listen := fs.String("listen", envOr("LISTEN", ":8080"), "address to listen on (env LISTEN)")

	var (
		root, healthListen *string
		maxConns           *int
	)

	if cmd == cmdServe {
		root = fs.String("root", envOr("WEB_DIR", "web/dist"), "directory with the built site (env WEB_DIR)")
		healthListen = fs.String("health-listen", envOr("HEALTH_LISTEN", ":8081"),
			"address of the liveness listener, outside the connection cap (env HEALTH_LISTEN)")

		n, err := strconv.Atoi(envOr("MAX_CONNS", strconv.Itoa(defaultMaxConns)))
		if err != nil {
			return fmt.Errorf("MAX_CONNS: %w", err)
		}

		maxConns = fs.Int("max-conns", n, "connections served at once, 0 for no cap (env MAX_CONNS)")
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

	if *maxConns < 0 {
		return errMaxConns
	}

	opts := options{listen: *listen, healthListen: *healthListen, root: *root, maxConns: *maxConns}

	return serve(ctx, opts, stdout, slog.New(slog.NewTextHandler(stderr, nil)), shutdownGrace)
}

func envOr(name, fallback string) string {
	if v, ok := os.LookupEnv(name); ok && v != "" {
		return v
	}

	return fallback
}

const (
	// shutdownGrace is how long requests in flight get to finish after SIGTERM;
	// the chart's terminationGracePeriodSeconds covers it and its preStop sleep.
	shutdownGrace = 10 * time.Second

	// These timeouts set how fast the maxConns slots turn over: no connection
	// holds one for longer than 30 s without a client that makes progress. 10 s
	// to send the request headers, 20 s for the rest of the request, 20 s for the
	// answer (the largest file is a few hundred kilobytes: through the ingress it
	// is written in milliseconds, directly it needs 12 KB/s), 20 s idle between
	// two requests (nginx kept 65 s), and a connection the client stops reading
	// from is dropped after 20 s (setStallTimeout). With the cap full, further
	// connections wait in the kernel's accept queue and are served maxConns at a
	// time as these run out.
	readHeaderTimeout = 10 * time.Second
	readTimeout       = 20 * time.Second
	writeTimeout      = 20 * time.Second
	idleTimeout       = 20 * time.Second
	stallTimeout      = 20 * time.Second
	// nginx took headers of up to 4 x 8 KiB and a request line of up to 8 KiB; the
	// handler answers 414 above that (server.requestLineTooLong), so the line must
	// get through to it.
	maxHeaderBytes = 32 << 10

	healthcheckTimeout = 3 * time.Second

	// defaultMaxConns is the cap on connections served at once. A client that
	// stops reading a download costs about 125 KiB (net/http's copy buffer, the
	// connection's goroutine and buffers, and the kernel's socket buffers, which
	// count against the container's memory limit but not against GOMEMLIMIT):
	// with no cap, about 800 such clients get a 128 MiB container OOM-killed.
	// At 256 a flood of 2,500 to 5,000 of them peaked at 65 to 86 MiB across
	// runs, up to about 90 MiB (512: 120 MiB, too close to the limit).
	defaultMaxConns = 256
)

// options are what serve needs from the command line.
type options struct {
	listen, healthListen, root string
	maxConns                   int
}

// serve runs the site on opts.listen and the liveness listener on
// opts.healthListen until ctx is cancelled, then gives the requests in flight
// grace to finish. If either listener cannot bind, or either server stops on
// its own, serve stops both and returns the error.
func serve(ctx context.Context, opts options, accessLog io.Writer, log *slog.Logger, grace time.Duration) error {
	site, err := server.New(opts.root, accessLog)
	if err != nil {
		return err
	}
	defer site.Close()

	ln, hln, err := listen(ctx, opts)
	if err != nil {
		return err
	}

	srvs := []*http.Server{httpServer(site), healthServer()}

	log.Info("listening", "addr", ln.Addr().String(), "health_addr", hln.Addr().String(),
		"root", opts.root, "max_conns", opts.maxConns)

	errc := make(chan error, len(srvs))

	go func() { errc <- srvs[0].Serve(ln) }()
	go func() { errc <- srvs[1].Serve(hln) }()

	select {
	case err := <-errc:
		for _, srv := range srvs {
			_ = srv.Close()
		}

		// the other one ends with http.ErrServerClosed, from Close
		if other := <-errc; !errors.Is(other, http.ErrServerClosed) {
			err = errors.Join(err, other)
		}

		return err
	case <-ctx.Done():
	}

	log.Info("shutting down")

	// ctx is cancelled already; keep its values but give requests in flight time to finish
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), grace)
	defer cancel()

	for _, srv := range srvs {
		if err := shutdown(shutdownCtx, srv, log); err != nil {
			return err
		}
	}

	for range srvs {
		if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}

	return nil
}

// listen opens the main listener, capped at opts.maxConns, and the health
// listener; both or neither.
func listen(ctx context.Context, opts options) (net.Listener, net.Listener, error) {
	lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error { return setStallTimeout(c, stallTimeout) }}

	ln, err := lc.Listen(ctx, "tcp", opts.listen)
	if err != nil {
		return nil, nil, err
	}

	hln, err := new(net.ListenConfig).Listen(ctx, "tcp", opts.healthListen)
	if err != nil {
		_ = ln.Close()

		return nil, nil, fmt.Errorf("health listener: %w", err)
	}

	if opts.maxConns > 0 {
		ln = limitConns(ln, opts.maxConns)
	}

	return ln, hln, nil
}

// shutdown stops srv gracefully, and closes the connections still open when
// ctx is done.
func shutdown(ctx context.Context, srv *http.Server, log *slog.Logger) error {
	err := srv.Shutdown(ctx)
	if err == nil {
		return nil
	}

	if !errors.Is(err, context.DeadlineExceeded) {
		return err
	}

	// A connection still busy when the grace is over (a slow download, a client
	// that never finishes its request) is cut: stopping is what SIGTERM asked
	// for, so this is a clean exit, not a failure.
	log.Warn("shutdown grace is over, closing the connections still open")

	_ = srv.Close()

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
