package progress

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func TestReporterTTYFormattingAndFinishLine(t *testing.T) {
	var buf bytes.Buffer
	rep := New(&buf, true, true)
	rep.width = 100

	rep.Update(Event{
		Phase:          "Backup",
		Percent:        0.5,
		BytesDone:      512 * 1024 * 1024,
		TotalBytes:     1024 * 1024 * 1024,
		FilesDone:      50,
		TotalFiles:     100,
		SecondsElapsed: 10,
		CurrentItem:    "/home/user/Documents/very/deeply/nested/project/archive-file-name.tar.zst",
	})

	out := buf.String()
	if !strings.HasPrefix(out, "\r\033[2K") {
		t.Fatalf("expected TTY clear prefix, got %q", out)
	}
	for _, want := range []string{"Backup", "[##########----------]", "50%", "512.0 MiB / 1.0 GiB", "50/100 files", "ETA 00:10"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in TTY output %q", want, out)
		}
	}
	stripped := strings.TrimPrefix(out, "\r\033[2K")
	if len(stripped) > 100 {
		t.Errorf("line exceeded terminal width 100 (len=%d): %q", len(stripped), stripped)
	}

	buf.Reset()
	rep.FinishLine()
	if buf.String() != "\r\033[2K" {
		t.Errorf("expected FinishLine to clear active TTY line, got %q", buf.String())
	}

	// Second FinishLine should be a no-op because line is already cleared.
	buf.Reset()
	rep.FinishLine()
	if buf.String() != "" {
		t.Errorf("expected second FinishLine to be empty, got %q", buf.String())
	}
}

func TestReporterNonTTYThrottling(t *testing.T) {
	var buf bytes.Buffer
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	rep := New(&buf, true, false)
	rep.now = func() time.Time { return now }

	// First event -> printed (phase change + bucket 0)
	rep.Update(Event{Phase: "Backup", Percent: 0.02, FilesDone: 2, TotalFiles: 100})
	// Same bucket, only 2s later -> suppressed
	now = now.Add(2 * time.Second)
	rep.Update(Event{Phase: "Backup", Percent: 0.08, FilesDone: 8, TotalFiles: 100})
	// Crosses 10% bucket -> printed
	now = now.Add(2 * time.Second)
	rep.Update(Event{Phase: "Backup", Percent: 0.15, FilesDone: 15, TotalFiles: 100})
	// Same bucket, 11s later -> printed by time interval
	now = now.Add(11 * time.Second)
	rep.Update(Event{Phase: "Backup", Percent: 0.18, FilesDone: 18, TotalFiles: 100})

	out := buf.String()
	if strings.ContainsAny(out, "\r\033") {
		t.Fatalf("non-TTY output must not contain carriage returns or ANSI escapes: %q", out)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 throttled non-TTY lines, got %d:\n%s", len(lines), out)
	}
}

func TestReporterSpinnerTTYAndNonTTY(t *testing.T) {
	var ttyBuf syncBuffer
	ttyRep := New(&ttyBuf, true, true)
	stop := ttyRep.StartSpinner("Applying retention")
	time.Sleep(180 * time.Millisecond)
	stop()
	stop() // idempotent

	out := ttyBuf.String()
	if !strings.Contains(out, "Applying retention") {
		t.Errorf("expected spinner label in output, got %q", out)
	}
	if !strings.HasSuffix(out, "\r\033[2K") {
		t.Errorf("expected stop() to clear line cleanly, got %q", out)
	}

	var plainBuf bytes.Buffer
	plainRep := New(&plainBuf, true, false)
	stopPlain := plainRep.StartSpinner("Capturing state")
	stopPlain()
	if plainBuf.String() != "  ... Capturing state\n" {
		t.Errorf("unexpected non-TTY spinner output: %q", plainBuf.String())
	}
}

func TestReporterDisabledAndNilSafe(t *testing.T) {
	var buf bytes.Buffer
	rep := New(&buf, false, true)
	rep.Update(Event{Phase: "Backup", Percent: 0.5})
	stop := rep.StartSpinner("Working")
	stop()
	rep.FinishLine()
	if buf.Len() != 0 {
		t.Errorf("expected disabled reporter to write nothing, got %q", buf.String())
	}

	var nilRep *Reporter
	nilRep.Update(Event{Phase: "Backup", Percent: 0.5})
	nilRep.StartSpinner("Working")()
	nilRep.FinishLine()
}
