package runner_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"backend/internal/runner"
)

// TestHelperProcess is invoked as a subprocess by tests in this package.
// It exits immediately unless GO_WANT_HELPER_PROCESS=1 is set.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}

	// Find "--" separator so mode and args follow cleanly.
	idx := slices.Index(os.Args, "--")
	if idx < 0 || idx+1 >= len(os.Args) {
		fmt.Fprintln(os.Stderr, "helper: missing mode")
		os.Exit(2)
	}
	mode := os.Args[idx+1]
	rest := os.Args[idx+2:]

	switch mode {
	case "ok":
		fmt.Println("line-1")
		fmt.Print("line-2\r\n")
		fmt.Print("line-3-no-newline")
		fmt.Fprint(os.Stderr, "err-hello")
		os.Exit(0)

	case "nonzero":
		code := 7
		if len(rest) > 0 {
			if parsed, err := strconv.Atoi(rest[0]); err == nil {
				code = parsed
			}
		}
		fmt.Println("before-fail")
		fmt.Fprintln(os.Stderr, "boom")
		os.Exit(code)

	case "child-sleep":
		// Grandchild process: sleeps until killed by process-group/job termination.
		time.Sleep(60 * time.Second)
		os.Exit(0)

	case "spawn-and-hang":
		if len(rest) != 1 {
			fmt.Fprintln(os.Stderr, "helper: expected pidfile path")
			os.Exit(2)
		}
		pidFile := rest[0]
		child := exec.Command(os.Args[0], "-test.run=TestHelperProcess", "--", "child-sleep")
		child.Env = append(os.Environ(), "GO_WANT_HELPER_PROCESS=1")
		if err := child.Start(); err != nil {
			fmt.Fprintf(os.Stderr, "helper: start child: %v\n", err)
			os.Exit(2)
		}
		if err := os.WriteFile(pidFile, []byte(strconv.Itoa(child.Process.Pid)), 0o600); err != nil {
			fmt.Fprintf(os.Stderr, "helper: write pidfile: %v\n", err)
			os.Exit(2)
		}
		fmt.Println("READY")
		time.Sleep(60 * time.Second)
		os.Exit(0)

	case "flood":
		const total = 5 << 20 // 5 MiB per stream
		const chunkSize = 4096
		outHead := []byte("OUT_HEAD_MARKER\n")
		outTail := []byte("\nOUT_TAIL_MARKER")
		errHead := []byte("ERR_HEAD_MARKER\n")
		errTail := []byte("\nERR_TAIL_MARKER")

		_, _ = os.Stdout.Write(outHead)
		_, _ = os.Stderr.Write(errHead)
		filler := bytes.Repeat([]byte("X"), chunkSize)
		for written := len(outHead); written < total-len(outTail); written += chunkSize {
			_, _ = os.Stdout.Write(filler)
			_, _ = os.Stderr.Write(filler)
		}
		_, _ = os.Stdout.Write(outTail)
		_, _ = os.Stderr.Write(errTail)
		os.Exit(0)

	case "long-line":
		// Emit a single line > 256 KiB (far beyond bufio.Scanner's 64 KiB limit),
		// followed by a normal short line.
		_, _ = os.Stdout.Write(bytes.Repeat([]byte("A"), 300*1024))
		_, _ = os.Stdout.Write([]byte("\nAFTER_LONG_LINE\n"))
		os.Exit(0)

	default:
		fmt.Fprintf(os.Stderr, "helper: unknown mode %q\n", mode)
		os.Exit(2)
	}
}

func helperSpec(mode string, extra ...string) runner.Spec {
	args := append([]string{"-test.run=TestHelperProcess", "--", mode}, extra...)
	return runner.Spec{
		Name: os.Args[0],
		Args: args,
		Env:  append(os.Environ(), "GO_WANT_HELPER_PROCESS=1"),
	}
}

func waitForPIDGone(t *testing.T, pid int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("orphan child process %d is still alive after %s", pid, timeout)
}

func readPIDFile(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read pidfile %s: %v", path, err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatalf("parse pid %q: %v", string(data), err)
	}
	return pid
}

func TestBoundedBuffer(t *testing.T) {
	tests := []struct {
		name      string
		maxBytes  int
		writes    []string
		wantHead  string
		wantTail  string
		wantTotal int64
		wantDrop  int64
		wantTrunc bool
	}{
		{
			name:      "empty",
			maxBytes:  10,
			writes:    nil,
			wantHead:  "",
			wantTail:  "",
			wantTotal: 0,
			wantDrop:  0,
			wantTrunc: false,
		},
		{
			name:      "zero cap counts bytes",
			maxBytes:  0,
			writes:    []string{"abcdef"},
			wantHead:  "",
			wantTail:  "",
			wantTotal: 6,
			wantDrop:  6,
			wantTrunc: true,
		},
		{
			name:      "exact fit not truncated",
			maxBytes:  10,
			writes:    []string{"01234", "56789"},
			wantHead:  "01234",
			wantTail:  "56789",
			wantTotal: 10,
			wantDrop:  0,
			wantTrunc: false,
		},
		{
			name:      "one byte over truncates",
			maxBytes:  10,
			writes:    []string{"0123456789X"},
			wantHead:  "01234",
			wantTail:  "6789X",
			wantTotal: 11,
			wantDrop:  1,
			wantTrunc: true,
		},
		{
			name:      "odd cap keeps head/2 and remainder in tail",
			maxBytes:  9,
			writes:    []string{"ABCDEFGHIJKLMNO"},
			wantHead:  "ABCD",
			wantTail:  "KLMNO",
			wantTotal: 15,
			wantDrop:  6,
			wantTrunc: true,
		},
		{
			name:      "multiple wraparound writes",
			maxBytes:  8,
			writes:    []string{"12", "3456", "78", "90", "ab", "cde"},
			wantHead:  "1234",
			wantTail:  "bcde",
			wantTotal: 15,
			wantDrop:  7,
			wantTrunc: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			buf := runner.NewBoundedBuffer(tc.maxBytes)
			for _, w := range tc.writes {
				if n, err := buf.Write([]byte(w)); err != nil || n != len(w) {
					t.Fatalf("Write(%q) = (%d, %v), want (%d, nil)", w, n, err, len(w))
				}
			}
			got := buf.Snapshot()
			if string(got.Head) != tc.wantHead {
				t.Errorf("Head = %q, want %q", got.Head, tc.wantHead)
			}
			if string(got.Tail) != tc.wantTail {
				t.Errorf("Tail = %q, want %q", got.Tail, tc.wantTail)
			}
			if got.TotalBytes != tc.wantTotal {
				t.Errorf("TotalBytes = %d, want %d", got.TotalBytes, tc.wantTotal)
			}
			if got.DroppedBytes != tc.wantDrop {
				t.Errorf("DroppedBytes = %d, want %d", got.DroppedBytes, tc.wantDrop)
			}
			if got.Truncated != tc.wantTrunc {
				t.Errorf("Truncated = %v, want %v", got.Truncated, tc.wantTrunc)
			}
		})
	}
}

func TestRunOKAndStreamingLines(t *testing.T) {
	var mu sync.Mutex
	var lines []runner.Line

	spec := helperSpec("ok")
	spec.OnStdoutLine = func(l runner.Line) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, l)
	}

	res, err := runner.Run(context.Background(), spec)
	if err != nil {
		t.Fatalf("Run returned unexpected error: %v", err)
	}
	if res.Outcome != runner.OutcomeOK {
		t.Errorf("Outcome = %q, want %q", res.Outcome, runner.OutcomeOK)
	}
	if res.ExitCode != 0 {
		t.Errorf("ExitCode = %d, want 0", res.ExitCode)
	}

	wantLines := []runner.Line{
		{Text: "line-1", Truncated: false},
		{Text: "line-2", Truncated: false},
		{Text: "line-3-no-newline", Truncated: false},
	}
	if !slices.Equal(lines, wantLines) {
		t.Errorf("streamed lines = %+v, want %+v", lines, wantLines)
	}
	if got := res.Stderr.Text(); got != "err-hello" {
		t.Errorf("Stderr = %q, want %q", got, "err-hello")
	}
}

func TestRunNonZero(t *testing.T) {
	res, err := runner.Run(context.Background(), helperSpec("nonzero", "7"))
	if err == nil {
		t.Fatal("expected error for non-zero exit, got nil")
	}
	if res.Outcome != runner.OutcomeNonZero {
		t.Errorf("Outcome = %q, want %q", res.Outcome, runner.OutcomeNonZero)
	}
	if res.ExitCode != 7 {
		t.Errorf("ExitCode = %d, want 7", res.ExitCode)
	}
	if !strings.Contains(res.Stdout.Text(), "before-fail") {
		t.Errorf("Stdout = %q, expected before-fail", res.Stdout.Text())
	}
	if !strings.Contains(res.Stderr.Text(), "boom") {
		t.Errorf("Stderr = %q, expected boom", res.Stderr.Text())
	}
}

func TestRunStartFailed(t *testing.T) {
	tests := []struct {
		name string
		spec runner.Spec
	}{
		{
			name: "empty command name",
			spec: runner.Spec{Name: ""},
		},
		{
			name: "missing binary",
			spec: runner.Spec{Name: "flakescope-nonexistent-binary-xyz"},
		},
		{
			name: "missing working directory",
			spec: runner.Spec{
				Dir:  filepath.Join(t.TempDir(), "does-not-exist"),
				Name: os.Args[0],
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, err := runner.Run(context.Background(), tc.spec)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if res.Outcome != runner.OutcomeStartFailed {
				t.Errorf("Outcome = %q, want %q", res.Outcome, runner.OutcomeStartFailed)
			}
			if res.ExitCode != -1 {
				t.Errorf("ExitCode = %d, want -1", res.ExitCode)
			}
		})
	}
}

func TestRunTimeoutKillsWholeProcessTree(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	spec := helperSpec("spawn-and-hang", pidFile)
	spec.Timeout = 400 * time.Millisecond
	spec.WaitDelay = 500 * time.Millisecond

	res, err := runner.Run(context.Background(), spec)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
	if res.Outcome != runner.OutcomeTimedOut {
		t.Errorf("Outcome = %q, want %q", res.Outcome, runner.OutcomeTimedOut)
	}

	childPID := readPIDFile(t, pidFile)
	waitForPIDGone(t, childPID, 2*time.Second)
}

func TestRunCancelKillsWholeProcessTree(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	spec := helperSpec("spawn-and-hang", pidFile)
	spec.WaitDelay = 500 * time.Millisecond
	spec.OnStdoutLine = func(l runner.Line) {
		if l.Text == "READY" {
			cancel()
		}
	}

	res, err := runner.Run(ctx, spec)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if res.Outcome != runner.OutcomeCancelled {
		t.Errorf("Outcome = %q, want %q", res.Outcome, runner.OutcomeCancelled)
	}

	childPID := readPIDFile(t, pidFile)
	waitForPIDGone(t, childPID, 2*time.Second)
}

func TestRunFloodOutputIsBoundedWithHeadAndTail(t *testing.T) {
	const capBytes = 4096
	spec := helperSpec("flood")
	spec.MaxOutputBytes = capBytes

	res, err := runner.Run(context.Background(), spec)
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if res.Outcome != runner.OutcomeOK {
		t.Errorf("Outcome = %q, want %q", res.Outcome, runner.OutcomeOK)
	}

	for _, stream := range []struct {
		name string
		cap  runner.Capture
		head string
		tail string
	}{
		{name: "stdout", cap: res.Stdout, head: "OUT_HEAD_MARKER", tail: "OUT_TAIL_MARKER"},
		{name: "stderr", cap: res.Stderr, head: "ERR_HEAD_MARKER", tail: "ERR_TAIL_MARKER"},
	} {
		if !stream.cap.Truncated {
			t.Errorf("%s: expected Truncated=true", stream.name)
		}
		if stream.cap.DroppedBytes <= 0 {
			t.Errorf("%s: expected DroppedBytes > 0, got %d", stream.name, stream.cap.DroppedBytes)
		}
		if kept := len(stream.cap.Head) + len(stream.cap.Tail); kept > capBytes {
			t.Errorf("%s: kept %d bytes, exceeds cap %d", stream.name, kept, capBytes)
		}
		if !strings.Contains(string(stream.cap.Head), stream.head) {
			t.Errorf("%s: Head missing marker %q", stream.name, stream.head)
		}
		if !strings.Contains(string(stream.cap.Tail), stream.tail) {
			t.Errorf("%s: Tail missing marker %q", stream.name, stream.tail)
		}
		if !strings.Contains(stream.cap.Text(), "truncated") {
			t.Errorf("%s: Text() missing truncation marker", stream.name)
		}
	}
}

func TestRunVeryLongLineDoesNotFail(t *testing.T) {
	var mu sync.Mutex
	var lines []runner.Line

	spec := helperSpec("long-line")
	spec.MaxLineBytes = 1024
	spec.MaxOutputBytes = 4096
	spec.OnStdoutLine = func(l runner.Line) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, l)
	}

	res, err := runner.Run(context.Background(), spec)
	if err != nil {
		t.Fatalf("Run failed on very long line: %v", err)
	}
	if res.Outcome != runner.OutcomeOK {
		t.Errorf("Outcome = %q, want %q", res.Outcome, runner.OutcomeOK)
	}
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2", len(lines))
	}
	if !lines[0].Truncated || len(lines[0].Text) != 1024 {
		t.Errorf("line 0 = (len=%d, truncated=%v), want (len=1024, truncated=true)", len(lines[0].Text), lines[0].Truncated)
	}
	if lines[1].Truncated || lines[1].Text != "AFTER_LONG_LINE" {
		t.Errorf("line 1 = %+v, want {Text:AFTER_LONG_LINE Truncated:false}", lines[1])
	}
}
