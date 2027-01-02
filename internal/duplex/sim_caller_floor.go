package duplex

import (
	"bufio"
	"encoding/json"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// Only the host's dial receipt can associate a simulator floor with a phone call.
type simCallerFloor struct {
	path   atomic.Pointer[string]
	held   bool
	finals []string
	last   *asrRun
}

func (f *simCallerFloor) active() bool {
	path := f.path.Load()
	if path == nil {
		return false
	}
	_, err := os.Stat(*path)
	return err == nil
}

func floorForCall(ledger, call string) string {
	file, err := os.Open(ledger)
	if err != nil {
		return ""
	}
	defer file.Close()
	end, err := file.Seek(0, io.SeekEnd)
	if err != nil {
		return ""
	}
	start := max(int64(0), end-32768)
	if _, err = file.Seek(start, io.SeekStart); err != nil {
		return ""
	}
	rows := bufio.NewScanner(file)
	if start > 0 {
		rows.Scan()
	}
	for rows.Scan() {
		var row struct{ Call, Run string }
		if json.Unmarshal(rows.Bytes(), &row) == nil && row.Call == call && strings.HasPrefix(row.Run, "sim-") && filepath.Base(row.Run) == row.Run {
			return filepath.Join(filepath.Dir(ledger), "caller-floors", row.Run)
		}
	}
	return ""
}

func (e *Engine) bindSimCallerFloor() {
	ledger := os.Getenv("GOLIVE_SIM_DIAL_LEDGER")
	if ledger == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return
		}
		ledger = filepath.Join(home, "golive-sim", "data", "dials.jsonl")
		if _, err := os.Stat(ledger); err != nil {
			return
		}
	}
	if e.opts.CallID == "" {
		return
	}
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		for i := 0; i < 40; i++ {
			if path := floorForCall(ledger, e.opts.CallID); path != "" {
				e.simFloor.path.Store(&path)
				return
			}
			select {
			case <-e.ctx.Done():
				return
			case <-time.After(125 * time.Millisecond):
			}
		}
	}()
}

func (e *Engine) checkSimFloor() bool {
	f := &e.simFloor
	if f.active() {
		if !f.held && e.assistantHasFloor() && !e.hangingUp() {
			e.captureInterruption()
			e.interrupt()
		}
		f.held = true
		return true
	}
	f.held = false
	if f.last != nil && !e.userOpen && !e.awaitingFinal() {
		run, text := f.last, strings.Join(f.finals, "，")
		f.last, f.finals = nil, nil
		e.onFinalTranscript(run, text)
	}
	return false
}

func simulatorQuoteLatency() time.Duration {
	return time.Duration(3000+rand.IntN(7001)) * time.Millisecond
}
