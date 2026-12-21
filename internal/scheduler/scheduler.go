// Package scheduler starts jobs on their cron schedules.
package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/VaultForge-home/vaultforge/internal/jobs"
)

// Scheduler wraps cron and remembers which entry belongs to which job.
type Scheduler struct {
	c   *cron.Cron
	ids map[string]cron.EntryID
}

// Start schedules every job that has a cron expression. Jobs without one
// (like the manual block-level backup) only run from the app or CLI.
func Start(ctx context.Context, r *jobs.Runner, log *slog.Logger) (*Scheduler, error) {
	s := &Scheduler{c: cron.New(cron.WithLocation(time.Local)), ids: map[string]cron.EntryID{}}
	for _, j := range r.Cfg.Jobs {
		if j.Schedule == "" {
			continue
		}
		id := j.ID
		eid, err := s.c.AddFunc(j.Schedule, func() {
			if _, err := r.RunJob(ctx, id); err != nil && !errors.Is(err, jobs.ErrBusy) {
				log.Error("scheduled job failed", "job", id, "err", err)
			}
		})
		if err != nil {
			return nil, err
		}
		s.ids[id] = eid
		log.Info("scheduled", "job", id, "cron", j.Schedule)
	}
	s.c.Start()
	go func() { <-ctx.Done(); s.c.Stop() }()
	return s, nil
}

// Next returns when each scheduled job runs next, for the dashboard.
func (s *Scheduler) Next() map[string]time.Time {
	out := map[string]time.Time{}
	for job, eid := range s.ids {
		out[job] = s.c.Entry(eid).Next
	}
	return out
}
