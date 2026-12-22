package progress

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"
)

const (
	defaultWidth     = 100
	minWidth         = 40
	barWidth         = 20
	nonTTYInterval   = 10 * time.Second
	spinnerTickDelay = 150 * time.Millisecond
)

// Event describes an incremental progress snapshot for backup, restore, or file staging.
type Event struct {
	Phase            string
	Percent          float64 // 0.0..1.0; < 0 if indeterminate
	BytesDone        uint64
	TotalBytes       uint64
	FilesDone        uint64
	TotalFiles       uint64
	SecondsElapsed   uint64
	SecondsRemaining uint64
	CurrentItem      string
}

// Reporter renders live TTY progress bars/spinners or throttled plain log lines.
type Reporter struct {
	mu            sync.Mutex
	w             io.Writer
	enabled       bool
	isTTY         bool
	width         int
	now           func() time.Time
	hasActiveLine bool
	lastPhase     string
	lastBucket    int
	lastPrint     time.Time
}

// New creates a Reporter with explicit enabled and TTY flags.
func New(w io.Writer, enabled bool, isTTY bool) *Reporter {
	return &Reporter{
		w:          w,
		enabled:    enabled && w != nil,
		isTTY:      isTTY,
		width:      defaultWidth,
		now:        time.Now,
		lastBucket: -1,
	}
}

// NewAuto creates a Reporter that automatically detects whether w is a terminal and its width.
func NewAuto(w io.Writer, disabled bool) *Reporter {
	if disabled || w == nil {
		return New(w, false, false)
	}
	isTTY := false
	width := defaultWidth
	if f, ok := w.(*os.File); ok {
		fd := int(f.Fd())
		if term.IsTerminal(fd) {
			isTTY = true
			if tw, _, err := term.GetSize(fd); err == nil && tw > 0 {
				if tw < minWidth {
					width = minWidth
				} else {
					width = tw
				}
			}
		}
	}
	r := New(w, true, isTTY)
	r.width = width
	return r
}

// Update renders an incremental progress event.
func (r *Reporter) Update(ev Event) {
	if r == nil || !r.enabled || r.w == nil {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.isTTY {
		line := formatTTYLine(ev, r.width)
		_, _ = fmt.Fprintf(r.w, "\r\033[2K%s", line)
		r.hasActiveLine = true
		return
	}

	pct := clampPercent(ev.Percent)
	bucket := -1
	if pct >= 0 {
		bucket = int(pct * 10)
		if bucket > 10 {
			bucket = 10
		}
	}

	now := r.now()
	phaseChanged := ev.Phase != "" && ev.Phase != r.lastPhase
	bucketAdvanced := bucket >= 0 && bucket > r.lastBucket
	intervalElapsed := r.lastPrint.IsZero() || now.Sub(r.lastPrint) >= nonTTYInterval

	if !phaseChanged && !bucketAdvanced && !intervalElapsed {
		return
	}

	r.lastPhase = ev.Phase
	if bucket > r.lastBucket {
		r.lastBucket = bucket
	}
	r.lastPrint = now

	_, _ = fmt.Fprintln(r.w, formatPlainLine(ev))
}

// StartSpinner starts a progress spinner on TTYs (or prints a single status line in non-TTY mode).
// Callers must invoke the returned stop function before printing subsequent output.
func (r *Reporter) StartSpinner(label string) func() {
	if r == nil || !r.enabled || r.w == nil {
		return func() {}
	}

	if !r.isTTY {
		r.mu.Lock()
		_, _ = fmt.Fprintf(r.w, "  ... %s\n", label)
		r.mu.Unlock()
		return func() {}
	}

	frames := []rune{'|', '/', '-', '\\'}
	start := r.now()
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)

	writeFrame := func(idx int) {
		elapsed := uint64(r.now().Sub(start).Seconds())
		line := fmt.Sprintf("  %c %s (%s)", frames[idx%len(frames)], label, FormatDuration(elapsed))
		if len(line) > r.width && r.width > 3 {
			line = line[:r.width-3] + "..."
		}
		r.mu.Lock()
		_, _ = fmt.Fprintf(r.w, "\r\033[2K%s", line)
		r.hasActiveLine = true
		r.mu.Unlock()
	}

	writeFrame(0)

	go func() {
		defer wg.Done()
		ticker := time.NewTicker(spinnerTickDelay)
		defer ticker.Stop()
		idx := 1
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				writeFrame(idx)
				idx++
			}
		}
	}()

	var once sync.Once
	return func() {
		once.Do(func() {
			close(done)
			wg.Wait()
			r.mu.Lock()
			if r.hasActiveLine {
				_, _ = fmt.Fprint(r.w, "\r\033[2K")
				r.hasActiveLine = false
			}
			r.mu.Unlock()
		})
	}
}

// FinishLine clears any active TTY progress bar line and resets throttling state.
func (r *Reporter) FinishLine() {
	if r == nil || !r.enabled || r.w == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.isTTY && r.hasActiveLine {
		_, _ = fmt.Fprint(r.w, "\r\033[2K")
		r.hasActiveLine = false
	}
	r.lastPhase = ""
	r.lastBucket = -1
	r.lastPrint = time.Time{}
}

func formatTTYLine(ev Event, maxWidth int) string {
	if maxWidth <= 0 {
		maxWidth = defaultWidth
	}

	var b strings.Builder
	b.WriteString("  ")
	if ev.Phase != "" {
		b.WriteString(ev.Phase)
		b.WriteByte(' ')
	}

	pct := clampPercent(ev.Percent)
	if pct >= 0 {
		filled := int(pct * barWidth)
		if filled > barWidth {
			filled = barWidth
		}
		b.WriteByte('[')
		b.WriteString(strings.Repeat("#", filled))
		b.WriteString(strings.Repeat("-", barWidth-filled))
		b.WriteByte(']')
		fmt.Fprintf(&b, " %3d%%", int(pct*100+0.5))
	} else {
		b.WriteString("[....................]")
	}

	if metrics := formatMetrics(ev, pct); metrics != "" {
		b.WriteString(" | ")
		b.WriteString(metrics)
	}

	line := b.String()
	if ev.CurrentItem != "" {
		avail := maxWidth - len(line) - 3
		if avail >= 12 {
			line += " | " + TruncatePath(ev.CurrentItem, avail)
		}
	}
	if len(line) > maxWidth && maxWidth > 3 {
		line = line[:maxWidth-3] + "..."
	}
	return line
}

func formatPlainLine(ev Event) string {
	var parts []string
	prefix := "  "
	if ev.Phase != "" {
		prefix += ev.Phase + ": "
	}
	pct := clampPercent(ev.Percent)
	if pct >= 0 {
		parts = append(parts, fmt.Sprintf("%d%%", int(pct*100+0.5)))
	}
	if m := formatMetrics(ev, pct); m != "" {
		parts = append(parts, m)
	}
	if len(parts) == 0 {
		return strings.TrimSpace(prefix)
	}
	return prefix + strings.Join(parts, " | ")
}

func formatMetrics(ev Event, pct float64) string {
	var segs []string
	if ev.TotalBytes > 0 || ev.BytesDone > 0 {
		if ev.TotalBytes > 0 {
			segs = append(segs, fmt.Sprintf("%s / %s", FormatBytes(ev.BytesDone), FormatBytes(ev.TotalBytes)))
		} else {
			segs = append(segs, FormatBytes(ev.BytesDone))
		}
	}
	if ev.TotalFiles > 0 || ev.FilesDone > 0 {
		if ev.TotalFiles > 0 {
			segs = append(segs, fmt.Sprintf("%d/%d files", ev.FilesDone, ev.TotalFiles))
		} else {
			segs = append(segs, fmt.Sprintf("%d files", ev.FilesDone))
		}
	}
	if eta := effectiveETA(ev, pct); eta > 0 {
		segs = append(segs, "ETA "+FormatDuration(eta))
	} else if ev.SecondsElapsed > 0 {
		segs = append(segs, FormatDuration(ev.SecondsElapsed))
	}
	return strings.Join(segs, " | ")
}

func effectiveETA(ev Event, pct float64) uint64 {
	if ev.SecondsRemaining > 0 {
		return ev.SecondsRemaining
	}
	if ev.SecondsElapsed >= 2 && pct >= 0.01 && pct < 1.0 {
		est := float64(ev.SecondsElapsed) * (1.0 - pct) / pct
		if est >= 1 {
			return uint64(est + 0.5)
		}
	}
	return 0
}

func clampPercent(p float64) float64 {
	if p < 0 {
		return -1
	}
	if p > 1 {
		return 1
	}
	return p
}

// FormatBytes formats a byte count using binary IEC units.
func FormatBytes(b uint64) string {
	const (
		kib = 1024
		mib = 1024 * kib
		gib = 1024 * mib
		tib = 1024 * gib
	)
	switch {
	case b >= tib:
		return fmt.Sprintf("%.1f TiB", float64(b)/float64(tib))
	case b >= gib:
		return fmt.Sprintf("%.1f GiB", float64(b)/float64(gib))
	case b >= mib:
		return fmt.Sprintf("%.1f MiB", float64(b)/float64(mib))
	case b >= kib:
		return fmt.Sprintf("%.1f KiB", float64(b)/float64(kib))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

// FormatDuration formats seconds as MM:SS or HH:MM:SS.
func FormatDuration(secs uint64) string {
	h := secs / 3600
	m := (secs % 3600) / 60
	s := secs % 60
	if h > 0 {
		return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

// TruncatePath shortens path to at most maxLen characters while preserving start and filename.
func TruncatePath(path string, maxLen int) string {
	if maxLen <= 0 || len(path) <= maxLen {
		return path
	}
	if maxLen <= 3 {
		return path[len(path)-maxLen:]
	}
	if maxLen <= 10 {
		return "..." + path[len(path)-(maxLen-3):]
	}
	head := (maxLen - 3) / 3
	tail := maxLen - 3 - head
	return path[:head] + "..." + path[len(path)-tail:]
}
