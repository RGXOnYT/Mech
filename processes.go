package mech

import (
	"bytes"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
)

// Background processes, the Hermes process-tool shape: start a long-running
// command (dev server, watcher, build) in the workspace, poll its output,
// kill it when done. Output is kept as a capped tail buffer so a chatty
// server cannot grow memory without bound. Killing stops the shell
// process; anything it spawned may outlive it.

type bgProcess struct {
	id      string
	command string
	cmd     *exec.Cmd
	out     *cappedBuffer
	done    chan struct{}
	err     error
	started time.Time
}

type cappedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Write(p)
	if b.buf.Len() > b.max {
		data := b.buf.Bytes()
		b.buf.Reset()
		b.buf.Write(data[len(data)-b.max:])
	}
	return len(p), nil
}

func (b *cappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

const maxProcessOutput = 64 << 10

// ProcessAction runs one process-tool call: start, poll, kill or list.
func (w *Workspace) ProcessAction(action, command, id string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "start":
		return w.processStart(command)
	case "poll":
		return w.processPoll(id)
	case "kill":
		return w.processKill(id)
	case "list":
		return w.processList(), nil
	default:
		return "", fmt.Errorf("unknown process action %q (start, poll, kill, list)", action)
	}
}

func shellCommand(command string) (*exec.Cmd, error) {
	if _, err := exec.LookPath("powershell.exe"); err == nil {
		return exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", command), nil
	}
	if _, err := exec.LookPath("pwsh"); err == nil {
		return exec.Command("pwsh", "-NoProfile", "-NonInteractive", "-Command", command), nil
	}
	if _, err := exec.LookPath("cmd.exe"); err == nil {
		return exec.Command("cmd.exe", "/c", command), nil
	}
	return nil, fmt.Errorf("no shell on this machine")
}

func (w *Workspace) processStart(command string) (string, error) {
	command = strings.TrimSpace(command)
	if command == "" {
		return "", fmt.Errorf("process start needs a command")
	}
	cmd, err := shellCommand(command)
	if err != nil {
		return "", err
	}
	cmd.Dir = w.root
	buf := &cappedBuffer{max: maxProcessOutput}
	cmd.Stdout = buf
	cmd.Stderr = buf
	hideConsole(cmd)
	if err := cmd.Start(); err != nil {
		return "", err
	}
	w.procsMu.Lock()
	if w.procs == nil {
		w.procs = map[string]*bgProcess{}
	}
	w.procSeq++
	id := fmt.Sprintf("p%d", w.procSeq)
	p := &bgProcess{id: id, command: command, cmd: cmd, out: buf, done: make(chan struct{}), started: time.Now()}
	w.procs[id] = p
	w.procsMu.Unlock()
	go func() {
		p.err = cmd.Wait()
		close(p.done)
	}()
	return fmt.Sprintf("started %s: %s", id, command), nil
}

func (w *Workspace) processLookup(id string) (*bgProcess, bool) {
	w.procsMu.Lock()
	defer w.procsMu.Unlock()
	p, ok := w.procs[id]
	return p, ok
}

func (w *Workspace) processPoll(id string) (string, error) {
	p, ok := w.processLookup(id)
	if !ok {
		return "", fmt.Errorf("no process %q — use action list to see them", id)
	}
	out := strings.TrimSpace(p.out.String())
	if out == "" {
		out = "(no output yet)"
	}
	var status string
	select {
	case <-p.done:
		if p.err != nil {
			status = fmt.Sprintf("exited: %v", p.err)
		} else {
			status = "exited cleanly"
		}
	default:
		status = fmt.Sprintf("running for %s", time.Since(p.started).Round(time.Second))
	}
	return fmt.Sprintf("%s (%s)\n%s", p.id, status, truncateRunes(out, 8000)), nil
}

func (w *Workspace) processKill(id string) (string, error) {
	p, ok := w.processLookup(id)
	if !ok {
		return "", fmt.Errorf("no process %q — use action list to see them", id)
	}
	select {
	case <-p.done:
		return fmt.Sprintf("%s already exited", id), nil
	default:
	}
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
	}
	return fmt.Sprintf("killed %s: %s", id, p.command), nil
}

func (w *Workspace) processList() string {
	w.procsMu.Lock()
	procs := make([]*bgProcess, 0, len(w.procs))
	for _, p := range w.procs {
		procs = append(procs, p)
	}
	w.procsMu.Unlock()
	if len(procs) == 0 {
		return "(no background processes)"
	}
	sort.Slice(procs, func(i, j int) bool { return procs[i].started.Before(procs[j].started) })
	var b strings.Builder
	for _, p := range procs {
		status := "running"
		select {
		case <-p.done:
			status = "exited"
		default:
		}
		fmt.Fprintf(&b, "%s %s for %s: %s\n", p.id, status, time.Since(p.started).Round(time.Second), clipRunes(p.command, 100))
	}
	return strings.TrimRight(b.String(), "\n")
}
