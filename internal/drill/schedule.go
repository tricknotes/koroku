package drill

import (
	"context"
	"errors"
	"time"

	"github.com/tricknotes/koroku/internal/backup"
	"github.com/tricknotes/koroku/internal/drain"
	"github.com/tricknotes/koroku/internal/store"
)

// dueAt is the daily check at which the scheduled drill after one that
// started at lastStart is due: the app's number of days later, counted in
// daily checks. Counting checks and not hours keeps the interval when a
// drill starts late, behind the drills of other apps or a busy repository.
func (s *Service) dueAt(app store.App, lastStart time.Time) time.Time {
	return s.NextRun(lastStart.In(s.opts.Location).AddDate(0, 0, app.RestoreDrillDays-1))
}

// Due reports whether a scheduled drill of the app is due at now: drills
// are on, and there was no drill yet or the check dueAt names has come.
func (s *Service) Due(app store.App, lastStart *time.Time, now time.Time) bool {
	if app.RestoreDrillDays <= 0 {
		return false
	}
	return lastStart == nil || !now.Before(s.dueAt(app, *lastStart))
}

// Overdue reports whether the scheduled drills of the app have fallen
// behind: none has started for twice its number of days.
func Overdue(app store.App, lastStart *time.Time, now time.Time) bool {
	if app.RestoreDrillDays <= 0 || lastStart == nil {
		return false
	}
	return now.Sub(*lastStart) > 2*time.Duration(app.RestoreDrillDays)*24*time.Hour
}

// NextRun is when the schedule next looks for due drills.
func (s *Service) NextRun(now time.Time) time.Time {
	return backup.NextRun(now, s.opts.Hour, 0, s.opts.Location)
}

// NextDrill is when the next scheduled drill of the app is expected to
// start: the first daily check at or after the moment it is due. Nil when
// its drills are off or backups are not configured.
func (s *Service) NextDrill(app store.App, lastStart *time.Time, now time.Time) *time.Time {
	if app.RestoreDrillDays <= 0 || s.opts.Repository == nil {
		return nil
	}
	if lastStart != nil {
		if due := s.dueAt(app, *lastStart); due.After(now) {
			return &due
		}
	}
	next := s.NextRun(now)
	return &next
}

// Run drills the apps that are due, once a day at the configured hour,
// until ctx is done. Apps are drilled one after another. When the
// repository is held by something else the schedule waits and tries again,
// until the window after the hour closes; what is left runs the next day.
// Without backups there is nothing to drill, and the loop only beats.
func (s *Service) Run(ctx context.Context) error {
	s.mu.Lock()
	s.base = ctx
	s.mu.Unlock()
	next := s.NextRun(s.opts.Clock.Now())
	if s.Configured() {
		s.opts.Logger.Info("restore drill schedule", "next", next.UTC().Format(time.RFC3339))
	}
	timer := time.NewTimer(s.opts.PollInterval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
		s.opts.Heartbeat.Beat()
		now := s.opts.Clock.Now()
		if s.Configured() && !now.Before(next) {
			if now.After(next.Add(s.opts.Window)) {
				next = s.NextRun(now)
			} else if s.runDue(ctx) {
				next = s.NextRun(now)
			}
		}
		timer.Reset(s.opts.PollInterval)
	}
}

// runDue drills every app that is due. It reports false when the
// repository was busy and the remaining apps should be tried again.
func (s *Service) runDue(ctx context.Context) bool {
	apps, err := s.dueApps(ctx)
	if err != nil {
		s.opts.Logger.Error("listing the apps for restore drills failed", "error", err)
		return true
	}
	for _, app := range apps {
		if ctx.Err() != nil {
			return false
		}
		busy := s.opts.Heartbeat.Busy()
		drill, ok, err := s.RunScheduled(ctx, app)
		busy()
		switch {
		case errors.Is(err, ErrBusy), errors.Is(err, drain.ErrDraining):
			s.opts.Logger.Info("restore drills wait: the backup repository is in use")
			return false
		case err != nil:
			s.opts.Logger.Error("scheduled restore drill failed to start", "app", app.Slug, "error", err)
		case ok:
			s.opts.Logger.Info("scheduled restore drill finished", "app", app.Slug, "drill", drill.ID, "status", drill.Status)
		}
	}
	return true
}

// dueApps lists the apps whose scheduled drill is due, review apps left
// out (ARCHITECTURE 10.12).
func (s *Service) dueApps(ctx context.Context) ([]store.App, error) {
	apps, err := s.opts.Store.ListApps(ctx)
	if err != nil {
		return nil, err
	}
	reviews, err := s.opts.Store.ListReviewApps(ctx, 0)
	if err != nil {
		return nil, err
	}
	review := map[int64]bool{}
	for _, r := range reviews {
		review[r.AppID] = true
	}
	now := s.opts.Clock.Now()
	var due []store.App
	for _, app := range apps {
		if review[app.ID] {
			continue
		}
		last, err := s.opts.Store.LastRestoreDrillStart(ctx, app.ID)
		if err != nil {
			return nil, err
		}
		if s.Due(app, last, now) {
			due = append(due, app)
		}
	}
	return due, nil
}
