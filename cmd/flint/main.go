package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/flint-pay/flint-cli/internal/cli"
	apispec "github.com/flint-pay/flint-cli/internal/spec"
)

var (
	version    = "3.0.0-beta.1"
	commit     = "unknown"
	buildDate  = "unknown"
	schemaHash = "development"
)

// duplicateSignalWindow is how long further signals are ignored after the
// first one. A single Ctrl-C can arrive more than once within milliseconds:
// the terminal signals the whole foreground process group, and the npm wrapper
// also forwards its own copy. A deliberate second signal after the window
// still stops a command that is stuck during cleanup.
var duplicateSignalWindow = time.Second

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(argv []string) (exitCode int) {
	exitCode = cli.ExitSoftware
	defer func() {
		if recover() != nil {
			fmt.Fprintf(os.Stderr, "flint encountered an internal error (version %s). No sensitive diagnostic data was printed.\n", version)
			exitCode = cli.ExitSoftware
		}
	}()
	if err := apispec.CheckCatalog(schemaHash); err != nil {
		fmt.Fprintln(os.Stderr, "Flint could not verify its embedded command catalog. Reinstall the CLI or regenerate the catalog before building.")
		return cli.ExitSoftware
	}
	ctx, stop, waitForSecret := signalContext(context.Background())
	defer stop()
	app := cli.New(cli.BuildInfo{
		Version:    version,
		Commit:     commit,
		BuildDate:  buildDate,
		APIVersion: apispec.APIVersion(),
		SchemaHash: schemaHash,
	})
	app.Context = ctx
	app.WaitForSecret = waitForSecret
	return app.Run(argv)
}

// signalContext returns a context canceled by the first interrupt or
// termination signal, which requests graceful cancellation. Duplicate signals
// within duplicateSignalWindow are discarded. An in-flight secret handoff
// needs cancellation to unwind the request and remove its reservation.
func signalContext(parent context.Context) (context.Context, func(), func() <-chan struct{}) {
	ctx, cancel := context.WithCancel(parent)
	signals := make(chan os.Signal, 1)
	// Preserve nohup and the shell's handling of background jobs.
	signal.Notify(signals, syscall.SIGTERM)
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGHUP} {
		if !signal.Ignored(sig) {
			signal.Notify(signals, sig)
		}
	}
	var waiting atomic.Bool
	abort := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer signal.Stop(signals)
		defer close(abort)
		var first os.Signal
		select {
		case first = <-signals:
		case <-done:
			return
		}
		cancel()
		// Keep discarding signals for the whole window, even after stop: a
		// command that cancels quickly must not be killed by the duplicate
		// while the process exits.
		window := time.NewTimer(duplicateSignalWindow)
		defer window.Stop()
		for {
			select {
			case <-signals:
			case <-window.C:
				// TERM and HUP get only this short grace period. After
				// Ctrl-C keep receiving until the next deliberate signal.
				if first == os.Interrupt && waiting.Load() {
					select {
					case <-signals:
					case <-done:
					}
				}
				return
			}
		}
	}()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			close(done)
			cancel()
		})
	}
	waitForSecret := func() <-chan struct{} {
		waiting.Store(true)
		return abort
	}
	return ctx, stop, waitForSecret
}
