package mech

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// This file holds the tools that reach outside the sandbox: the shell, git,
// and launching an application.
//
// Every one of them is a *change*, so the approval policy always asks about
// them unless the operator has said otherwise. They are also bounded: a
// command runs for a limited time, in the workspace, and its output is
// captured rather than streamed to a console nobody is watching.

// CommandTimeout is how long a shell command may run.
const CommandTimeout = 120 * time.Second

// MaxCommandOutput is how much output a command may produce.
const MaxCommandOutput = 64 << 10

// RunShell runs a command in the workspace and returns what it printed.
//
// The command is run through the shell it names, with the workspace as the
// working directory, so relative paths mean what the operator expects.
func (w *Workspace) RunShell(shell string, command string) (string, error) {
	command = strings.TrimSpace(command)
	if command == "" {
		return "", fmt.Errorf("empty command")
	}
	switch shell {
	case "powershell", "pwsh":
		shell = "powershell.exe"
		if _, err := exec.LookPath("powershell.exe"); err != nil {
			if _, err2 := exec.LookPath("pwsh"); err2 != nil {
				return "", fmt.Errorf("no PowerShell on this machine")
			}
			shell = "pwsh"
		}
	case "cmd":
		shell = "cmd.exe"
	default:
		return "", fmt.Errorf("unknown shell %q", shell)
	}

	ctx, cancel := context.WithTimeout(context.Background(), CommandTimeout)
	defer cancel()

	var cmd *exec.Cmd
	if shell == "cmd.exe" {
		cmd = exec.CommandContext(ctx, shell, "/c", command)
	} else {
		cmd = exec.CommandContext(ctx, shell, "-NoProfile", "-NonInteractive", "-Command", command)
	}
	cmd.Dir = w.root
	out, err := cmd.CombinedOutput()
	text := clipOutput(string(out))
	if ctx.Err() == context.DeadlineExceeded {
		return text, fmt.Errorf("the command ran for longer than %s and was stopped", CommandTimeout)
	}
	if err != nil {
		return text, fmt.Errorf("%s", strings.TrimSpace(err.Error()))
	}
	if text == "" {
		return "(no output)", nil
	}
	return text, nil
}

// gitAllowed lists the git subcommands the tool will run. Everything else is
// refused: a free-form git command is a free-form shell command.
var gitAllowed = map[string]bool{
	"status": true, "log": true, "diff": true, "show": true, "branch": true,
	"add": true, "commit": true, "checkout": true, "switch": true, "restore": true,
	"init": true, "remote": true, "fetch": true, "pull": true, "push": true,
	"stash": true, "reset": true, "rev-parse": true, "ls-files": true, "blame": true,
	"config": true, "tag": true, "merge": true, "rebase": true, "cherry-pick": true,
}

// RunGit runs one git command in the workspace.
func (w *Workspace) RunGit(args string) (string, error) {
	fields := strings.Fields(args)
	if len(fields) == 0 {
		return "", fmt.Errorf("empty git command")
	}
	sub := strings.TrimPrefix(fields[0], "git")
	sub = strings.TrimSpace(sub)
	if sub == "" {
		return "", fmt.Errorf("give a git subcommand, e.g. \"status\" or \"log -5\"")
	}
	name := strings.Fields(sub)[0]
	if !gitAllowed[name] {
		return "", fmt.Errorf("git %s is not on the allowed list", name)
	}
	return w.RunShell("cmd", "git "+sub)
}

// CloneRepo clones a git repository into the workspace.
func (w *Workspace) CloneRepo(url, dir string) (string, error) {
	url = strings.TrimSpace(url)
	if url == "" {
		return "", fmt.Errorf("no repository url")
	}
	if dir == "" {
		dir = repoName(url)
	}
	full, err := w.Resolve(dir)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(full); err == nil {
		return "", fmt.Errorf("%s is already there", dir)
	}
	out, err := w.RunShell("cmd", "git clone --depth 1 "+url+" "+dir)
	if err != nil {
		return out, err
	}
	return "Cloned " + url + " into " + dir + "\n" + out, nil
}

// repoName guesses a folder name from a repository url.
func repoName(url string) string {
	name := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(url), "/"), ".git")
	if i := strings.LastIndexAny(name, "/:"); i >= 0 {
		name = name[i+1:]
	}
	if name == "" {
		return "repo"
	}
	return name
}

// OpenApp launches an application by name. The name is looked up in PATH
// first, then in the usual program folders.
func (w *Workspace) OpenApp(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("no application named")
	}
	if strings.ContainsAny(name, "/\\") {
		return "", fmt.Errorf("give the application's name, not a path")
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("%s was not found on this machine", name)
	}
	cmd := exec.Command(path)
	cmd.Dir = w.root
	if err := cmd.Start(); err != nil {
		return "", err
	}
	return "Started " + name, nil
}

// CloseApp stops a running application by name.
func (w *Workspace) CloseApp(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("no application named")
	}
	if strings.ContainsAny(name, "/\\") {
		return "", fmt.Errorf("give the application's name, not a path")
	}
	out, err := w.RunShell("cmd", "taskkill /IM "+name+" /F")
	if err != nil {
		return out, fmt.Errorf("could not close %s: %s", name, strings.TrimSpace(err.Error()))
	}
	return "Closed " + name + "\n" + out, nil
}

// Screenshot captures the screen and saves it in the workspace, so a vision
// subagent can be given the file.
func (w *Workspace) Screenshot(name string) (string, error) {
	png, err := CaptureScreen()
	if err != nil {
		return "", err
	}
	if name == "" {
		name = "shot-" + time.Now().Format("20060102-150405") + ".png"
	}
	if !strings.HasSuffix(strings.ToLower(name), ".png") {
		name += ".png"
	}
	full, err := w.Resolve(name)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(full, png, 0o644); err != nil {
		return "", err
	}
	return fmt.Sprintf("Captured the screen (%d bytes) into %s", len(png), w.rel(full)), nil
}

// clipOutput keeps a command's output inside a sane size.
func clipOutput(s string) string {
	if len(s) <= MaxCommandOutput {
		return strings.TrimRight(s, "\n")
	}
	return s[:MaxCommandOutput] + fmt.Sprintf("\n… (truncated, %d bytes in all)", len(s))
}
