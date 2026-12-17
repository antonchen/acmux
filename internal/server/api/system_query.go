package api

import (
	"cmp"
	"net/http"
	"time"
)

type schedulerInfo struct {
	DailyIntervalSeconds float64 `json:"daily_interval_seconds"`
	RetryJitterSeconds   float64 `json:"retry_jitter_seconds"`
	MaxAttempts          int     `json:"max_attempts"`
	PerCAConcurrency     int     `json:"per_ca_concurrency"`
}

type renewalInfo struct {
	BeforeDays int `json:"before_days"`
	ForceDays  int `json:"force_days"`
}

type systemInfo struct {
	Version       string        `json:"version"`
	UptimeSeconds int64         `json:"uptime_seconds"`
	Scheduler     schedulerInfo `json:"scheduler"`
	Renewal       renewalInfo   `json:"renewal"`
}

func (s *Server) systemInfo(w http.ResponseWriter, r *http.Request) {
	var uptime int64
	if !s.StartedAt.IsZero() {
		uptime = max(0, int64(time.Since(s.StartedAt)/time.Second))
	}
	scheduler := s.Config.Scheduler
	renewal := s.Config.Renewal
	respond(w, http.StatusOK, systemInfo{
		Version:       cmp.Or(s.Version, "v0.1.0"),
		UptimeSeconds: uptime,
		Scheduler: schedulerInfo{
			DailyIntervalSeconds: scheduler.DailyInterval.Seconds(),
			RetryJitterSeconds:   scheduler.RetryJitter.Seconds(),
			MaxAttempts:          scheduler.MaxAttempts,
			PerCAConcurrency:     scheduler.PerCAConcurrency,
		},
		Renewal: renewalInfo{BeforeDays: renewal.BeforeDays, ForceDays: renewal.ForceDays},
	})
}
