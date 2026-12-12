package lifecycle

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tricknotes/koroku/internal/store"
)

var now = time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC)

func TestExitFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if e, err := ReadExit(dir); err != nil || e != nil {
		t.Fatalf("no file: %+v, %v", e, err)
	}
	env := map[string]string{"SERVICE_RESULT": "watchdog", "EXIT_CODE": "dumped", "EXIT_STATUS": "ABRT"}
	want := ExitFromEnv(func(k string) string { return env[k] }, now, "boot-a")
	if err := WriteExit(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := ReadExit(dir)
	if err != nil || got == nil || *got != want {
		t.Fatalf("read %+v, %v; want %+v", got, err, want)
	}
	if err := RemoveExit(dir); err != nil {
		t.Fatal(err)
	}
	if err := RemoveExit(dir); err != nil {
		t.Fatalf("second remove: %v", err)
	}
	if e, _ := ReadExit(dir); e != nil {
		t.Fatalf("after remove: %+v", e)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Errorf("left files behind: %v", entries)
	}
}

func TestBrokenExitFileCountsAsNone(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if e, err := ReadExit(dir); err != nil || e != nil {
		t.Fatalf("broken file: %+v, %v", e, err)
	}
}

func TestNewStart(t *testing.T) {
	recorded := &store.KorokuStart{BootID: "boot-a", ExitRecorded: true}
	unrecorded := &store.KorokuStart{BootID: "boot-a"}
	exit := func(result string) *Exit {
		return &Exit{Result: result, ExitCode: "exited", ExitStatus: "0", At: now.Add(-time.Minute)}
	}
	cases := []struct {
		name     string
		prev     *store.KorokuStart
		exit     *Exit
		boot     string
		end      string
		rebooted bool
	}{
		{"first", nil, nil, "boot-a", store.EndFirst, false},
		{"stopped", recorded, exit("success"), "boot-a", store.EndStopped, false},
		{"stopped for a reboot", recorded, exit("success"), "boot-b", store.EndStopped, true},
		{"watchdog", recorded, exit("watchdog"), "boot-a", store.EndWatchdog, false},
		{"exit code", recorded, exit("exit-code"), "boot-a", store.EndCrashed, false},
		{"signal", recorded, exit("signal"), "boot-a", store.EndCrashed, false},
		{"oom", recorded, exit("oom-kill"), "boot-a", store.EndOOM, false},
		{"timeout", recorded, exit("timeout"), "boot-a", store.EndTimeout, false},
		{"unknown result", recorded, exit("start-limit-hit"), "boot-a", store.EndCrashed, false},
		{"restored", recorded, exit(ResultRestored), "boot-z", store.EndRestored, true},
		{"host went down", recorded, nil, "boot-b", store.EndHostDown, true},
		{"reboot without the hook", unrecorded, nil, "boot-b", store.EndUnknown, true},
		{"same boot, no record", recorded, nil, "boot-a", store.EndUnknown, false},
		{"no boot id", recorded, nil, "", store.EndUnknown, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st := NewStart(c.prev, c.exit, c.boot, "v1", now)
			if st.PreviousEnd != c.end || st.HostRebooted != c.rebooted {
				t.Fatalf("end %q rebooted %v; want %q %v", st.PreviousEnd, st.HostRebooted, c.end, c.rebooted)
			}
			if st.ExitRecorded != (c.exit != nil) {
				t.Errorf("exit recorded = %v", st.ExitRecorded)
			}
			if c.exit != nil && (st.Result != c.exit.Result || st.StoppedAt == nil || !st.StoppedAt.Equal(c.exit.At)) {
				t.Errorf("details not kept: %+v", st)
			}
		})
	}
}

func TestReadBootID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "boot_id")
	if got := ReadBootID(path); got != "" {
		t.Errorf("missing file: %q", got)
	}
	if err := os.WriteFile(path, []byte("1b2c\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ReadBootID(path); got != "1b2c" {
		t.Errorf("boot id = %q", got)
	}
}
