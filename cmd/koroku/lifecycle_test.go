package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tricknotes/koroku/internal/lifecycle"
	"github.com/tricknotes/koroku/internal/store"
)

// TestExitThenStart follows a koroku that the watchdog stopped: systemd
// runs record-exit, and the next serve records the start and removes the
// file.
func TestExitThenStart(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	configPath := filepath.Join(dir, "config.toml")
	configText := "base_domain = \"dev.example.com\"\ndata_dir = \"" + dataDir + "\"\nmaster_key_file = \"" +
		filepath.Join(dir, "master.key") + "\"\n[caddy]\nenabled = false\n"
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}
	bootID := filepath.Join(dir, "boot_id")
	if err := os.WriteFile(bootID, []byte("boot-a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(dataDir, "koroku.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	logger := slog.New(slog.DiscardHandler)
	t0 := time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC)

	recordStart(ctx, st, dataDir, "v1", t0, bootID, logger)

	env := map[string]string{"SERVICE_RESULT": "watchdog", "EXIT_CODE": "dumped", "EXIT_STATUS": "ABRT"}
	if err := recordExit([]string{"--config", configPath}, io.Discard, func(k string) string { return env[k] },
		t0.Add(time.Hour), bootID); err != nil {
		t.Fatal(err)
	}
	recordStart(ctx, st, dataDir, "v1", t0.Add(time.Hour+10*time.Second), bootID, logger)

	starts, err := st.ListKorokuStarts(ctx, 10)
	if err != nil || len(starts) != 2 {
		t.Fatalf("starts: %+v, %v", starts, err)
	}
	if starts[1].PreviousEnd != store.EndFirst {
		t.Errorf("first start: %+v", starts[1])
	}
	got := starts[0]
	if got.PreviousEnd != store.EndWatchdog || got.ExitStatus != "ABRT" || got.HostRebooted ||
		got.StoppedAt == nil || !got.StoppedAt.Equal(t0.Add(time.Hour)) {
		t.Errorf("after the watchdog: %+v", got)
	}
	if e, _ := lifecycle.ReadExit(dataDir); e != nil {
		t.Errorf("the file stays: %+v", e)
	}
}

func TestRecordExitOutsideSystemd(t *testing.T) {
	var stderr bytes.Buffer
	err := recordExit(nil, &stderr, func(string) string { return "" }, time.Now(), "/nonexistent")
	if err == nil {
		t.Fatal("record-exit without SERVICE_RESULT succeeded")
	}
}
