package cmd

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRunStart_RunsOrchestratorAndTUI(t *testing.T) {
	var mu sync.Mutex
	var calls []string

	orchStarted := make(chan struct{})
	runtime := startRuntime{
		runOrchestrator: func(ctx context.Context) error {
			mu.Lock()
			calls = append(calls, "orch")
			mu.Unlock()
			close(orchStarted)
			<-ctx.Done()
			return nil
		},
		runTUI: func(context.Context) error {
			mu.Lock()
			calls = append(calls, "tui")
			mu.Unlock()
			return nil
		},
	}

	var out bytes.Buffer
	if err := runStart(context.Background(), &out, runtime); err != nil {
		t.Fatalf("runStart() error: %v", err)
	}

	select {
	case <-orchStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("orchestrator did not start")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 2 {
		t.Fatalf("call count=%d, want 2", len(calls))
	}
	if !strings.Contains(out.String(), "orchestrator starting") {
		t.Fatalf("unexpected output: %q", out.String())
	}
}

func TestRunStart_PropagatesOrchestratorError(t *testing.T) {
	wantErr := errors.New("boom")
	runtime := startRuntime{
		runOrchestrator: func(context.Context) error {
			return wantErr
		},
		runTUI: func(ctx context.Context) error {
			<-ctx.Done()
			return nil
		},
	}

	err := runStart(context.Background(), &bytes.Buffer{}, runtime)
	if err == nil {
		t.Fatal("runStart() expected error")
	}
	if !strings.Contains(err.Error(), "boom") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRunStart_PropagatesTUIError(t *testing.T) {
	runtime := startRuntime{
		runOrchestrator: func(ctx context.Context) error {
			<-ctx.Done()
			return nil
		},
		runTUI: func(context.Context) error {
			return errors.New("tui failed")
		},
	}

	err := runStart(context.Background(), &bytes.Buffer{}, runtime)
	if err == nil {
		t.Fatal("runStart() expected error")
	}
	if !strings.Contains(err.Error(), "tui failed") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestNormalizeStartTarget(t *testing.T) {
	cases := []struct {
		name    string
		session string
		target  string
		want    string
	}{
		{
			name:    "default target uses session",
			session: "2-ta",
			target:  ".",
			want:    "2-ta",
		},
		{
			name:    "alias target rewrites to full session",
			session: "2-ta",
			target:  "ta:0.0",
			want:    "2-ta:0.0",
		},
		{
			name:    "pane target unchanged",
			session: "2-ta",
			target:  "%9",
			want:    "%9",
		},
		{
			name:    "different target session unchanged",
			session: "2-ta",
			target:  "dev:0.0",
			want:    "dev:0.0",
		},
		{
			name:    "empty session keeps dot",
			session: "",
			target:  ".",
			want:    ".",
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizeStartTarget(tc.session, tc.target); got != tc.want {
				t.Fatalf("normalizeStartTarget(%q, %q) = %q, want %q", tc.session, tc.target, got, tc.want)
			}
		})
	}
}
