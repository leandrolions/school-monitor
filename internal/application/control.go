package application

import (
	"context"
	"fmt"
	"sync"
	"time"

	"school-monitor/internal/domain"
)

const (
	initialCycleRetryDelay = 30 * time.Second
	maximumCycleRetryDelay = 90 * time.Minute
)

type RuntimeStatus struct {
	Connection         string `json:"connection"`
	Processing         string `json:"processing"`
	LastCycle          string `json:"last_cycle,omitempty"`
	LastSuccess        string `json:"last_success,omitempty"`
	LastError          string `json:"last_error,omitempty"`
	AppliedRevision    int64  `json:"applied_revision"`
	Busy               bool   `json:"busy"`
	ExternalProcessing bool   `json:"external_processing"`
}

type Control struct {
	store              AdminStore
	allowed            bool
	cycle              func(context.Context, domain.Settings, time.Time) error
	check              func(context.Context, domain.Settings) error
	retry              func(context.Context, domain.Settings, string) error
	metadata           map[string]any
	mu                 sync.RWMutex
	serial             sync.Mutex
	status             RuntimeStatus
	next               time.Time
	lastCycleAllGroups bool
	failures           int
	reconnect          chan struct{}
}

func NewControl(store AdminStore, allowed bool, metadata map[string]any, cycle func(context.Context, domain.Settings, time.Time) error, check func(context.Context, domain.Settings) error, retry func(context.Context, domain.Settings, string) error) *Control {
	return &Control{reconnect: make(chan struct{}, 1), store: store, allowed: allowed, metadata: metadata, cycle: cycle, check: check, retry: retry, status: RuntimeStatus{Connection: "unknown", Processing: "idle", ExternalProcessing: allowed}}
}
func (c *Control) Allowed() bool           { return c.allowed }
func (c *Control) Connection(state string) { c.mu.Lock(); c.status.Connection = state; c.mu.Unlock() }
func (c *Control) Status() RuntimeStatus   { c.mu.RLock(); defer c.mu.RUnlock(); return c.status }
func (c *Control) Integrations(timezone string) map[string]any {
	out := map[string]any{}
	for k, v := range c.metadata {
		if render, ok := v.(func(string) string); ok {
			out[k] = render(timezone)
		} else {
			out[k] = v
		}
	}
	out["runtime"] = c.Status()
	return out
}

// Step is the sole executor of automatic work and queued administrator commands.
// Status reads and configuration writes do not acquire the execution lock.
func (c *Control) Step(ctx context.Context, now time.Time) error {
	started := time.Now()
	c.serial.Lock()
	defer c.serial.Unlock()
	s, err := c.store.Settings(ctx)
	if err != nil {
		return err
	}
	if !c.allowed {
		c.mu.Lock()
		c.status.Connection = "paused"
		c.status.Processing = "paused"
		c.status.AppliedRevision = s.Revision
		c.mu.Unlock()
		return nil
	}
	cmd, err := c.store.NextCommand(ctx)
	if err != nil {
		return err
	}
	scopeFix := c.Status().Connection == "misconfigured" && s.MonitorAllGroups != c.lastCycleAllGroups
	if cmd == nil && now.Before(c.next) && !scopeFix {
		select {
		case <-c.reconnect:
		default:
			return nil
		}
	}
	c.mu.Lock()
	c.status.Busy = true
	c.status.AppliedRevision = s.Revision
	c.status.Processing = "running"
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.status.Busy = false
		if !s.AnalysisEnabled {
			c.status.Processing = "paused"
		} else {
			c.status.Processing = "idle"
		}
		c.mu.Unlock()
	}()
	if cmd != nil {
		switch cmd.Kind {
		case "retry":
			if !s.DeliveryEnabled {
				err = ErrDisabled
			} else if c.retry == nil {
				err = ErrDisabled
			} else {
				err = c.retry(ctx, s, cmd.Target)
			}
		case "hermes_check":
			if c.check == nil {
				err = ErrDisabled
			} else {
				err = c.check(ctx, s)
			}
		default:
			err = ErrInvalid
		}
		state, result := "completed", "Operation completed"
		if err != nil {
			state, result = "failed", SafeError(err)
		}
		if e := c.store.FinishCommand(context.WithoutCancel(ctx), cmd.ID, state, result); e != nil {
			return e
		}
		return err
	}
	if c.cycle == nil {
		return ErrDisabled
	}
	c.lastCycleAllGroups = s.MonitorAllGroups
	err = c.cycle(ctx, s, now)
	c.mu.Lock()
	c.status.LastCycle = now.UTC().Format(time.RFC3339)
	c.status.LastError = SafeError(err)
	if err == nil {
		c.status.LastSuccess = now.UTC().Format(time.RFC3339)
	}
	c.mu.Unlock()
	delay := initialCycleRetryDelay
	if err != nil {
		c.failures++
		for i := 1; i < c.failures && delay < maximumCycleRetryDelay; i++ {
			delay *= 2
		}
		if delay > maximumCycleRetryDelay {
			delay = maximumCycleRetryDelay
		}
	} else {
		c.failures = 0
	}
	c.next = now.Add(time.Since(started) + delay)
	return err
}

func (c *Control) Run(ctx context.Context, report func(error)) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		if err := c.Step(ctx, time.Now()); err != nil && ctx.Err() == nil {
			report(fmt.Errorf("worker operation failed: %w", err))
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
