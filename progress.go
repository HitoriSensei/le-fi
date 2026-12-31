package main

import (
	"fmt"
	"os"
	"time"

	"golang.org/x/term"

	"le-fi/internal/core"
)

// ---------------------------------------------------------------------
// Live transfer progress: spinner + elapsed time + byte counter while
// waiting/active, a final checkmark/cross line once it settles. Used by
// both the receiving side (bytes flowing in) and the sending side (bytes
// flowing out) - the verb shown ("receiving"/"sending") is just a label.
// ---------------------------------------------------------------------

// runSpinner renders live progress to ui until stop() is called. On a real
// terminal it redraws a single animated line in place; otherwise (output
// redirected to a file/pipe) it falls back to one plain line per update,
// at a slower interval, so a log file doesn't fill up with thousands of
// near-duplicate lines.
func runSpinner(ui *os.File, p *core.Progress) (stop func()) {
	isTTY := term.IsTerminal(int(ui.Fd()))
	frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	interval := 100 * time.Millisecond
	if !isTTY {
		interval = time.Second
	}

	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		i := 0
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				renderFrame(ui, frames[i%len(frames)], p, isTTY)
				i++
			}
		}
	}()
	return func() {
		close(stopCh)
		<-doneCh
	}
}

func renderFrame(ui *os.File, frame string, p *core.Progress, isTTY bool) {
	var line string
	switch p.Phase() {
	case core.PhaseActive:
		line = fmt.Sprintf("%s %s data... (%s, %s so far)",
			frame, p.Verb, formatDuration(p.XferElapsed()), formatBytes(p.Bytes.Load()))
	default: // phaseWaiting
		line = fmt.Sprintf("%s waiting for transfer to begin... (%s)",
			frame, formatDuration(time.Since(p.WaitStart)))
	}
	writeStatusLine(ui, line, isTTY)
}

func writeStatusLine(ui *os.File, line string, isTTY bool) {
	if isTTY {
		fmt.Fprintf(ui, "\r\033[K%s", line)
	} else {
		fmt.Fprintln(ui, line)
	}
}

// printFinal writes the terminal (in both senses) status line: a colored
// symbol on a real terminal, plain text otherwise.
func printFinal(ui *os.File, symbol, colorCode, message string) {
	isTTY := term.IsTerminal(int(ui.Fd()))
	if isTTY {
		fmt.Fprintf(ui, "\r\033[K\033[%sm%s\033[0m %s\n", colorCode, symbol, message)
	} else {
		fmt.Fprintf(ui, "%s %s\n", symbol, message)
	}
}

func formatDuration(d time.Duration) string {
	d = d.Round(time.Second)
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	m := d / time.Minute
	s := (d - m*time.Minute) / time.Second
	return fmt.Sprintf("%dm%02ds", m, s)
}

func formatBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for nn := n / unit; nn >= unit; nn /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
