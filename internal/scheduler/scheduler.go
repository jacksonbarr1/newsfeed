// Package scheduler builds editions at their configured slot times and purges old data.
package scheduler

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/jacksonbarr1/newsfeed/internal/edition"
	"github.com/jacksonbarr1/newsfeed/internal/settings"
)

// Run waits for the first collection pass (or 5 minutes), then checks every
// 30 seconds whether the most recent slot still needs its edition.
func Run(ctx context.Context, d *sql.DB, log *slog.Logger, collectorReady <-chan struct{}) {
	select {
	case <-collectorReady:
	case <-time.After(5 * time.Minute):
	case <-ctx.Done():
		return
	}
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	lastPurge := time.Time{}
	for {
		Tick(d, log, time.Now())
		if time.Since(lastPurge) > time.Hour {
			if st, err := settings.Load(d); err == nil {
				if err := edition.Purge(d, st); err != nil {
					log.Error("purge", "err", err)
				}
			}
			lastPurge = time.Now()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick builds the most recent slot's edition if it is missing and not too old.
func Tick(d *sql.DB, log *slog.Logger, now time.Time) {
	st, err := settings.Load(d)
	if err != nil {
		log.Error("load settings", "err", err)
		return
	}
	slots, err := settings.ParseSlots(st.Slots)
	if err != nil {
		log.Error("bad slots", "err", err)
		return
	}
	loc := st.Location()
	at, ok := settings.MostRecent(slots, now, loc)
	if !ok {
		return
	}
	var exists int
	d.QueryRow(`SELECT COUNT(*) FROM editions WHERE slot_key=?`, settings.SlotKey(at)).Scan(&exists)
	if exists > 0 {
		return
	}
	window := time.Duration(st.LateBuildHours) * time.Hour
	if window < 2*time.Minute {
		window = 2 * time.Minute
	}
	if now.Sub(at) > window {
		return // missed long ago: wait for the next slot instead of publishing a stale edition
	}
	id, err := edition.Build(d, st, at, "regular")
	if err != nil {
		log.Error("build edition", "slot", settings.SlotKey(at), "err", err)
		return
	}
	log.Info("edition built", "slot", settings.SlotKey(at), "id", id)
}
