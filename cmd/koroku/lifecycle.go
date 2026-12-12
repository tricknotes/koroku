package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/tricknotes/koroku/internal/config"
	"github.com/tricknotes/koroku/internal/lifecycle"
	"github.com/tricknotes/koroku/internal/store"
)

// recordExit implements `koroku record-exit`, which the unit runs as
// ExecStopPost after every end of koroku serve (ARCHITECTURE 10.11).
func recordExit(args []string, stderr io.Writer, getenv func(string) string, now time.Time, bootIDPath string) error {
	flags := flag.NewFlagSet("record-exit", flag.ContinueOnError)
	flags.SetOutput(stderr)
	configPath := flags.String("config", config.DefaultPath, "path to config.toml")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if getenv("SERVICE_RESULT") == "" {
		return errors.New("SERVICE_RESULT is not set: record-exit is meant to run as ExecStopPost of koroku.service")
	}
	// A config.toml that no longer loads may be why koroku ended; the end
	// is still worth keeping where the default data directory is.
	dataDir := config.Default().DataDir
	if cfg, err := config.Load(*configPath); err == nil {
		dataDir = cfg.DataDir
	} else {
		fmt.Fprintf(stderr, "koroku record-exit: %v; recording in %s\n", err, dataDir)
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return fmt.Errorf("create data directory: %w", err)
	}
	return lifecycle.WriteExit(dataDir, lifecycle.ExitFromEnv(getenv, now, lifecycle.ReadBootID(bootIDPath)))
}

// recordStart adds this start to the list and says in the log how the
// process before it ended. Failing to record does not stop koroku.
func recordStart(ctx context.Context, st *store.Store, dataDir, version string, now time.Time, bootIDPath string, logger *slog.Logger) {
	exit, err := lifecycle.ReadExit(dataDir)
	if err != nil {
		logger.Warn("how the previous koroku ended cannot be read", "error", err)
	}
	var prev *store.KorokuStart
	switch last, err := st.LatestKorokuStart(ctx); {
	case err == nil:
		prev = &last
	case !errors.Is(err, store.ErrNotFound):
		logger.Warn("the previous start of koroku cannot be read", "error", err)
		return
	}
	start := lifecycle.NewStart(prev, exit, lifecycle.ReadBootID(bootIDPath), version, now)
	if err := st.RecordKorokuStart(ctx, start); err != nil {
		logger.Warn("this start of koroku was not recorded", "error", err)
		return
	}
	if err := lifecycle.RemoveExit(dataDir); err != nil {
		logger.Warn("the record of the previous end stays", "error", err)
	}
	attrs := []any{"previous_end", start.PreviousEnd, "host_rebooted", start.HostRebooted}
	if start.ExitRecorded {
		attrs = append(attrs, "result", start.Result, "exit_code", start.ExitCode, "exit_status", start.ExitStatus)
	}
	if store.UnexpectedEnd(start.PreviousEnd) {
		logger.Warn("the previous koroku did not stop on purpose", attrs...)
	} else {
		logger.Info("koroku started", attrs...)
	}
}
