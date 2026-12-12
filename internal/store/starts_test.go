package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestKorokuStarts(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	if _, err := s.LatestKorokuStart(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty: %v", err)
	}
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	stopped := base.Add(-time.Second)
	for i, end := range []string{EndFirst, EndWatchdog, EndStopped} {
		st := KorokuStart{StartedAt: base.Add(time.Duration(i) * time.Hour), Version: "v1", BootID: "b", PreviousEnd: end}
		if end == EndWatchdog {
			st.ExitRecorded, st.Result, st.ExitCode, st.ExitStatus, st.StoppedAt = true, "watchdog", "dumped", "ABRT", &stopped
		}
		if err := s.RecordKorokuStart(ctx, st); err != nil {
			t.Fatal(err)
		}
	}
	latest, err := s.LatestKorokuStart(ctx)
	if err != nil || latest.PreviousEnd != EndStopped {
		t.Fatalf("latest: %+v, %v", latest, err)
	}
	list, err := s.ListKorokuStarts(ctx, 2)
	if err != nil || len(list) != 2 || list[1].PreviousEnd != EndWatchdog {
		t.Fatalf("list: %+v, %v", list, err)
	}
	w := list[1]
	if !w.ExitRecorded || w.ExitStatus != "ABRT" || w.StoppedAt == nil || !w.StoppedAt.Equal(stopped) {
		t.Errorf("details lost: %+v", w)
	}
	got, err := s.LatestUnexpectedStart(ctx, base)
	if err != nil || got.ID != w.ID {
		t.Fatalf("unexpected since base: %+v, %v", got, err)
	}
	if _, err := s.LatestUnexpectedStart(ctx, base.Add(90*time.Minute)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unexpected later: %v", err)
	}
}

func TestKorokuStartsKeepTheNewest(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i := range keptStarts + 5 {
		if err := s.RecordKorokuStart(ctx, KorokuStart{StartedAt: base.Add(time.Duration(i) * time.Minute), PreviousEnd: EndStopped}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := s.ListKorokuStarts(ctx, 1000)
	if err != nil || len(list) != keptStarts {
		t.Fatalf("kept %d, %v", len(list), err)
	}
	if !list[len(list)-1].StartedAt.Equal(base.Add(5 * time.Minute)) {
		t.Errorf("oldest kept = %v", list[len(list)-1].StartedAt)
	}
}
