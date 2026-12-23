package httpapi

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func mailServer() *Server {
	s := &Server{}
	s.startMail()
	return s
}

// workersGone waits until no worker is left, which a discarded Server relies on.
func workersGone(t *testing.T, s *Server) {
	t.Helper()
	done := make(chan struct{})
	go func() { s.mailDone.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("mail workers are still running")
	}
	s.mailMu.Lock()
	defer s.mailMu.Unlock()
	if s.mailBusy != 0 {
		t.Fatalf("%d workers counted after all ended", s.mailBusy)
	}
}

func TestMailWorkersRunOnlyWhileThereIsWork(t *testing.T) {
	s := mailServer()
	workersGone(t, s)
	for round := range 3 {
		var running, most, ran atomic.Int32
		for range 20 {
			if !s.enqueue(func(ctx context.Context) {
				n := running.Add(1)
				for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
				}
				if _, bounded := ctx.Deadline(); !bounded {
					t.Error("a job has no time limit")
				}
				time.Sleep(5 * time.Millisecond)
				running.Add(-1)
				ran.Add(1)
			}) {
				t.Fatal("a job was refused with room in the queue")
			}
		}
		workersGone(t, s)
		if ran.Load() != 20 || most.Load() != mailWorkers {
			t.Fatalf("round %d ran %d jobs, at most %d at once; want 20 and %d", round, ran.Load(), most.Load(), mailWorkers)
		}
	}
}

func TestStopMailWaitsForQueuedEmail(t *testing.T) {
	s := mailServer()
	var ran atomic.Int32
	for range 10 {
		s.enqueue(func(ctx context.Context) {
			time.Sleep(20 * time.Millisecond)
			if ctx.Err() == nil {
				ran.Add(1)
			}
		})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.StopMail(ctx); err != nil || ran.Load() != 10 {
		t.Fatalf("StopMail = %v after %d of 10 jobs", err, ran.Load())
	}
	if s.enqueue(func(context.Context) { ran.Add(1) }) {
		t.Fatal("a job was taken after StopMail")
	}
	if err := s.StopMail(ctx); err != nil || ran.Load() != 10 {
		t.Fatalf("a second StopMail = %v, %d jobs", err, ran.Load())
	}
}

// What was taken before the stop still runs; nothing is taken while it waits.
func TestStopMailTakesNothingWhileItWaits(t *testing.T) {
	s := mailServer()
	started, release := make(chan struct{}), make(chan struct{})
	var ran atomic.Int32
	s.enqueue(func(context.Context) { close(started); <-release; ran.Add(1) })
	<-started
	for range 3 {
		s.enqueue(func(context.Context) { ran.Add(1) })
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- s.StopMail(ctx) }()
	for deadline := time.Now().Add(5 * time.Second); s.enqueue(func(context.Context) {}); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("jobs are still taken while stopping")
		}
	}
	select {
	case err := <-stopped:
		t.Fatalf("StopMail = %v with an email still being sent", err)
	default:
	}
	close(release)
	if err := <-stopped; err != nil || ran.Load() != 4 {
		t.Fatalf("StopMail = %v, ran %d of the 4 taken before it", err, ran.Load())
	}
}

func TestStopMailIsBounded(t *testing.T) {
	s := mailServer()
	started := make(chan struct{}, mailWorkers)
	var dropped atomic.Bool
	for range mailWorkers {
		s.enqueue(func(ctx context.Context) { started <- struct{}{}; <-ctx.Done() })
	}
	for range mailWorkers {
		<-started
	}
	for range 3 {
		s.enqueue(func(context.Context) { dropped.Store(true) })
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	begun := time.Now()
	err := s.StopMail(ctx)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "3 still queued") {
		t.Fatalf("StopMail = %v, want the time limit and the 3 dropped", err)
	}
	if took := time.Since(begun); took > 5*time.Second {
		t.Fatalf("StopMail took %s", took)
	}
	workersGone(t, s)
	if dropped.Load() {
		t.Fatal("an email still queued at the end was sent")
	}
}

// Whatever ctx says, there is nothing to report when no email waited.
func TestStopMailWithoutWork(t *testing.T) {
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	for name, s := range map[string]*Server{"never served": {}, "idle": mailServer()} {
		for range 20 {
			if err := s.StopMail(ended); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
	}
}
