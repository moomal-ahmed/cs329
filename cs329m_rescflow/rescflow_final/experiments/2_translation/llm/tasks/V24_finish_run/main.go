// Adapted from armadaproject/armada internal/scheduler/scheduling/runner/async.go
// (AsyncSchedulingRunner.finishRun, trySetupRun). armadacontext is replaced by a
// small context stand-in whose log lines are collected and printed by main.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

var mode string

type runnerState int

const (
	Idle runnerState = iota
	RunRequested
	Running
	ResultReady
	Stopped
)

func (s runnerState) String() string {
	return [...]string{"Idle", "RunRequested", "Running", "ResultReady", "Stopped"}[s]
}

type SchedulerResult struct {
	Scheduled int
	duration  time.Duration
}

func (r *SchedulerResult) GetDuration() time.Duration { return r.duration }

type scheduleResult struct {
	schedulerResult *SchedulerResult
	err             error
}

// logCtx stands in for *armadacontext.Context.
type logCtx struct {
	context.Context
	logs *[]string
}

func (c *logCtx) Info(msg string)                    { *c.logs = append(*c.logs, "INFO "+msg) }
func (c *logCtx) Infof(f string, a ...interface{})   { *c.logs = append(*c.logs, "INFO "+fmt.Sprintf(f, a...)) }
func (c *logCtx) Warnf(f string, a ...interface{})   { *c.logs = append(*c.logs, "WARN "+fmt.Sprintf(f, a...)) }

type runDetails struct {
	ctx    *logCtx
	cancel context.CancelFunc
	done   chan struct{}
}

type AsyncSchedulingRunner struct {
	mu              sync.Mutex
	state           runnerState
	cancelRequested bool
	cancelFn        context.CancelFunc
	runDone         chan struct{}
	result          *scheduleResult
	cycleNumber     int
	logs            []string
}

func (r *AsyncSchedulingRunner) trySetupRun(ctx context.Context) *runDetails {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.state != RunRequested {
		return nil
	}

	select {
	case <-ctx.Done():
		r.state = Stopped
		return nil
	default:
	}

	r.state = Running
	runCtx, cancel := context.WithCancel(ctx)
	r.cycleNumber++
	done := make(chan struct{})
	r.cancelFn = cancel
	r.runDone = done
	return &runDetails{ctx: &logCtx{Context: runCtx, logs: &r.logs}, cancel: cancel, done: done}
}

// finishRun publishes the completed run's result (or drops it if Reset asked for cancellation)
func (r *AsyncSchedulingRunner) finishRun(result *SchedulerResult, err error, run *runDetails) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cancelFn = nil
	r.runDone = nil

	if r.cancelRequested {
		r.cancelRequested = false
		r.state = Idle
		run.ctx.Info("async scheduling cycle cancelled")
	} else {
		r.result = &scheduleResult{schedulerResult: result, err: err}
		r.state = ResultReady
		if err != nil {
			run.ctx.Warnf("async scheduling cycle completed with err %s", err)
		} else if result != nil {
			run.ctx.Infof("async scheduling cycle completed with success in %s", result.GetDuration())
		} else {
			run.ctx.Info("async scheduling cycle completed with no result")
		}
	}

	run.cancel()
	close(run.done)
}

// Reset asks an in-flight run to be dropped.
func (r *AsyncSchedulingRunner) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state == Running {
		r.cancelRequested = true
		if r.cancelFn != nil {
			r.cancelFn()
		}
	}
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	r := &AsyncSchedulingRunner{state: RunRequested}
	run := r.trySetupRun(context.Background())
	fmt.Println("run started", run != nil, "cycle", r.cycleNumber)

	var result *SchedulerResult
	var err error
	switch mode {
	case "error":
		err = errors.New("pool fairness overflow")
	case "noresult":
	default:
		result = &SchedulerResult{Scheduled: 3, duration: 1500 * time.Millisecond}
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-run.done
	}()
	if mode == "cancel" {
		r.Reset()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		r.finishRun(result, err, run)
	}()
	wg.Wait()

	r.mu.Lock()
	fmt.Println("state", r.state)
	fmt.Println("has result", r.result != nil, "cancelFn nil", r.cancelFn == nil, "runDone nil", r.runDone == nil)
	if r.result != nil {
		fmt.Println("result err", r.result.err != nil, "scheduled", r.result.schedulerResult != nil && r.result.schedulerResult.Scheduled == 3)
	}
	for _, l := range r.logs {
		fmt.Println("log", l)
	}
	r.mu.Unlock()
	fmt.Println("ctx cancelled", run.ctx.Err() != nil)
	fmt.Println("returned")
}
