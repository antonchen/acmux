package workflow

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"sync"
	"time"

	"acmux/internal/server/config"
	"acmux/internal/server/dns"
)

// New constructs a single scheduler for the server process.
func New(db *sql.DB, cfg *config.Config, providers *dns.Service) *Engine {
	return &Engine{DB: db, Config: cfg, DNS: providers, wake: make(chan struct{}, 1), active: make(map[string]int), locks: make(map[int64]*sync.Mutex)}
}

func (e *Engine) issuerLock(id int64) *sync.Mutex {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.locks[id] == nil {
		e.locks[id] = new(sync.Mutex)
	}
	return e.locks[id]
}

// Wake recalculates the earliest runnable job after a committed change.
func (e *Engine) Wake() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

// Acquire reserves one CA slot until the returned function is called.
func (e *Engine) Acquire(directory string) (func(), bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.active[directory] >= e.Config.Scheduler.PerCAConcurrency {
		return nil, false
	}
	e.active[directory]++
	return func() {
		e.mu.Lock()
		e.active[directory]--
		e.mu.Unlock()
		e.Wake()
	}, true
}

type task struct {
	id, issuerID, due       int64
	kind, status, directory string
}

// Run prioritizes interrupted jobs, then dispatches queued jobs in due order.
func (e *Engine) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer workers.Wait()
	defer cancel()
	running := map[int64]bool{}
	done := make(chan int64)
	timer := time.NewTimer(0)
	defer timer.Stop()
	var checked int64 = -1
	for ctx.Err() == nil {
		now := time.Now()
		batch := e.batch(now)
		if batch != checked {
			if err := e.scan(ctx, now); err != nil {
				return err
			}
			checked = batch
		}
		next := time.Unix(batch+int64(e.Config.Scheduler.DailyInterval/time.Second), 0)
		rows, err := e.DB.QueryContext(ctx, `SELECT j.id,j.issuer_id,j.kind,j.status,coalesce(j.next_run_at,0),
 json_extract(a.directory,'$.url')
 FROM jobs j JOIN issuers i ON i.id=j.issuer_id
 JOIN ca_accounts a ON a.id=i.ca_account_id
 WHERE j.status IN ('running','queued') ORDER BY j.status='running' DESC,j.next_run_at,j.id`)
		if err != nil {
			return err
		}
		var tasks []task
		for rows.Next() {
			var t task
			if err := rows.Scan(&t.id, &t.issuerID, &t.kind, &t.status, &t.due, &t.directory); err != nil {
				rows.Close()
				return err
			}
			if running[t.id] {
				continue
			}
			if t.due > now.Unix() {
				if due := time.Unix(t.due, 0); due.Before(next) {
					next = due
				}
				continue
			}
			tasks = append(tasks, t)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, t := range tasks {
			if ctx.Err() != nil {
				break
			}
			lock := e.issuerLock(t.issuerID)
			if !lock.TryLock() {
				continue
			}
			var release func()
			if t.kind == "issue" {
				releaseSlot, ok := e.Acquire(t.directory)
				if !ok {
					lock.Unlock()
					continue
				}
				release = func() {
					releaseSlot()
					lock.Unlock()
					e.Wake()
				}
			} else {
				release = func() { lock.Unlock(); e.Wake() }
			}
			if t.status == "queued" {
				var claimed int64
				err := e.DB.QueryRowContext(ctx, `UPDATE jobs SET status='running',next_run_at=NULL,attempts=attempts+1
 WHERE id=? AND status='queued' AND next_run_at<=? AND issuer_id=? AND
 (kind='publish' OR EXISTS(SELECT 1 FROM issuers i JOIN ca_accounts a ON a.id=i.ca_account_id
 WHERE i.id=jobs.issuer_id AND json_extract(a.directory,'$.url')=?)) RETURNING id`, t.id, now.Unix(), t.issuerID, t.directory).Scan(&claimed)
				if err != nil {
					if release != nil {
						release()
					}
					if errors.Is(err, sql.ErrNoRows) {
						continue
					}
					return err
				}
			}
			running[t.id] = true
			workers.Go(func() {
				if release != nil {
					defer release()
				}
				e.execute(ctx, t)
				select {
				case done <- t.id:
				case <-ctx.Done():
				}
			})
		}
		timer.Reset(time.Until(next))
		select {
		case <-ctx.Done():
		case id := <-done:
			delete(running, id)
		case <-e.wake:
		case <-timer.C:
		}
	}
	return nil
}

func (e *Engine) execute(ctx context.Context, t task) {
	start := time.Now()
	var err error
	if t.kind == "issue" {
		j := issuance{id: t.id, issuerID: t.issuerID}
		result, cause := e.issue(ctx, &j)
		err = cause
		if err == nil {
			err = e.commit(ctx, &j, result, time.Now())
		}
	} else {
		err = e.publish(ctx, t)
	}
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		if dbErr := e.fail(ctx, t.id, err, time.Now()); dbErr != nil {
			slog.Error("cannot persist job failure", "job_id", t.id, "error", dbErr)
		}
		return
	}
	slog.Info("job finished", "job_id", t.id, "kind", t.kind, "elapsed", time.Since(start))
}
