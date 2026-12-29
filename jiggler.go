package kvm

import (
	"context"
	"fmt"
	"math/rand"
	"sync"
	"time"
	_ "time/tzdata"

	"github.com/134ARG/xkvm/internal/tzdata"
	"github.com/go-co-op/gocron/v2"
)

type JigglerConfig struct {
	Enabled                bool   `json:"enabled"`
	InactivityLimitSeconds int    `json:"inactivity_limit_seconds"`
	JitterPercentage       int    `json:"jitter_percentage"`
	ScheduleCronTab        string `json:"schedule_cron_tab"`
	Timezone               string `json:"timezone,omitempty"`
}

var jigglerMu sync.Mutex
var scheduler gocron.Scheduler

func rpcSetJigglerState(enabled bool) error {
	return updateConfig(func(c *Config) error { c.Jiggler.Enabled = enabled; return nil })
}

func rpcGetJigglerState() bool { return currentConfig().Jiggler.Enabled }

func rpcGetTimezones() []string {
	return tzdata.TimeZones
}

func rpcGetJigglerConfig() (JigglerConfig, error) {
	return currentConfig().Jiggler, nil
}

func rpcSetJigglerConfig(settings JigglerConfig) error {
	jigglerMu.Lock()
	defer jigglerMu.Unlock()
	next, err := newJigglerScheduler(settings)
	if err != nil {
		return fmt.Errorf("error scheduling jiggler crontab: %w", err)
	}
	if err = updateConfig(func(c *Config) error {
		c.Jiggler = settings
		return nil
	}); err != nil {
		_ = next.Shutdown()
		return err
	}
	if scheduler != nil {
		_ = scheduler.Shutdown()
	}
	scheduler = next
	scheduler.Start()
	return nil
}

func initJiggler() {
	s, err := newJigglerScheduler(currentConfig().Jiggler)
	if err != nil {
		logger.Error().Err(err).Msg("error scheduling jiggler crontab")
		return
	}
	scheduler = s
	scheduler.Start()
}

// Validate a replacement without stopping the live scheduler or running a job.
func newJigglerScheduler(settings JigglerConfig) (gocron.Scheduler, error) {
	cronTab := settings.ScheduleCronTab
	// Apply timezone if specified and valid
	if settings.Timezone != "" && settings.Timezone != "UTC" {
		// Validate timezone before applying
		if _, err := time.LoadLocation(settings.Timezone); err != nil {
			logger.Warn().Msgf("Invalid timezone '%s', falling back to UTC: %v", settings.Timezone, err)
			// Don't add TZ prefix, let it run in UTC
		} else {
			cronTab = fmt.Sprintf("TZ=%s %s", settings.Timezone, cronTab)
		}
	}

	s, err := gocron.NewScheduler()
	if err != nil {
		return nil, err
	}
	var job gocron.Job
	job, err = s.NewJob(gocron.CronJob(cronTab, true), gocron.NewTask(func(ctx context.Context) {
		runJiggler(ctx, job)
	}))
	if err != nil {
		_ = s.Shutdown()
		return nil, err
	}
	return s, nil
}

func runJiggler(ctx context.Context, job gocron.Job) {
	config := currentConfig()
	if !config.Jiggler.Enabled {
		return
	}
	if pct := config.Jiggler.JitterPercentage; pct != 0 {
		runs, err := job.NextRuns(2)
		if err != nil || len(runs) < 2 {
			return
		}
		jitter := time.Duration(rand.Float64() * float64(pct) / 100 * float64(runs[1].Sub(runs[0])))
		select {
		case <-ctx.Done():
			return
		case <-time.After(jitter):
		}
	}
	if currentConfig().Jiggler.Enabled {
		inactivitySeconds := config.Jiggler.InactivityLimitSeconds
		timeSinceLastInput := time.Since(gadget.GetLastUserInputTime())
		logger.Debug().Msgf("Time since last user input %v", timeSinceLastInput)
		if timeSinceLastInput > time.Duration(inactivitySeconds)*time.Second {
			logger.Debug().Msg("Jiggling mouse...")
			//TODO: change to rel mouse
			err := rpcAbsMouseReport(1, 1, 0)
			if err != nil {
				logger.Warn().Msgf("Failed to jiggle mouse: %v", err)
			}
			err = rpcAbsMouseReport(0, 0, 0)
			if err != nil {
				logger.Warn().Msgf("Failed to reset mouse position: %v", err)
			}
		}
	}
}
