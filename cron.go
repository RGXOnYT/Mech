package mech

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Cron jobs, the Hermes shape: named prompts on a schedule, persisted in
// the profile (cron.json), fired by an in-app scheduler into their own
// background sessions. Schedules accept 5-field cron expressions
// (min hour dom month dow) plus @hourly/@daily/@weekly/@monthly and
// "@every 15m" Go-duration forms.

type CronJob struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Schedule string `json:"schedule"`
	Prompt   string `json:"prompt"`
	Mode     string `json:"mode,omitempty"` // build|plan|review|research; empty = build
	Enabled  bool   `json:"enabled"`
	LastRun  string `json:"lastRun,omitempty"`
	NextRun  string `json:"nextRun,omitempty"`
}

func cronPath() (string, bool) {
	dir, ok := profileDir()
	if !ok {
		return "", false
	}
	return filepath.Join(dir, "cron.json"), true
}

// LoadCronJobs reads the stored jobs, sorted by name. Missing or corrupt
// storage reads as no jobs — a broken cron file must not stop the app.
func LoadCronJobs() []CronJob {
	path, ok := cronPath()
	if !ok {
		return nil
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var jobs []CronJob
	if err := json.Unmarshal(body, &jobs); err != nil {
		return nil
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].Name < jobs[j].Name })
	return jobs
}

// SaveCronJobs writes the job list back to the profile.
func SaveCronJobs(jobs []CronJob) error {
	path, ok := cronPath()
	if !ok {
		return fmt.Errorf("no profile directory: %%LOCALAPPDATA%% is not set")
	}
	if jobs == nil {
		jobs = []CronJob{}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	body, err := json.MarshalIndent(jobs, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(body, '\n'), 0o600)
}

func cronJobByID(jobs []CronJob, idOrName string) int {
	want := strings.ToLower(strings.TrimSpace(idOrName))
	for i, j := range jobs {
		if strings.EqualFold(j.ID, want) || strings.EqualFold(j.Name, want) {
			return i
		}
	}
	return -1
}

// NextCronTime computes the first occurrence of schedule strictly after
// `after`.
func NextCronTime(schedule string, after time.Time) (time.Time, error) {
	s := strings.TrimSpace(schedule)
	lower := strings.ToLower(s)
	switch lower {
	case "@hourly":
		t := after.Truncate(time.Hour)
		if !t.After(after) {
			t = t.Add(time.Hour)
		}
		return t, nil
	case "@daily":
		d := time.Date(after.Year(), after.Month(), after.Day(), 0, 0, 0, 0, after.Location())
		if !d.After(after) {
			d = d.AddDate(0, 0, 1)
		}
		return d, nil
	case "@weekly":
		d := time.Date(after.Year(), after.Month(), after.Day(), 0, 0, 0, 0, after.Location())
		delta := (8 - int(after.Weekday())) % 7 // days until next Monday (Sun=0)
		if delta == 0 {
			delta = 7
		}
		d = d.AddDate(0, 0, delta)
		return d, nil
	case "@monthly":
		d := time.Date(after.Year(), after.Month(), 1, 0, 0, 0, 0, after.Location())
		if !d.After(after) {
			d = d.AddDate(0, 1, 0)
		}
		return d, nil
	}
	if strings.HasPrefix(lower, "@every ") {
		d, err := time.ParseDuration(strings.TrimSpace(s[len("@every "):]))
		if err != nil || d <= 0 {
			return time.Time{}, fmt.Errorf("bad @every duration in %q", schedule)
		}
		return after.Add(d), nil
	}
	fields := strings.Fields(s)
	if len(fields) != 5 {
		return time.Time{}, fmt.Errorf("schedule %q needs 5 fields (min hour dom month dow) or @daily/@every 15m", schedule)
	}
	months := map[string]int{"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6, "jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12}
	dows := map[string]int{"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6}
	subst := func(field string, names map[string]int) string {
		for name, v := range names {
			field = strings.ReplaceAll(strings.ToLower(field), name, strconv.Itoa(v))
		}
		return field
	}
	minSet, _, err := parseCronField(fields[0], 0, 59)
	if err != nil {
		return time.Time{}, fmt.Errorf("minute field: %w", err)
	}
	hourSet, _, err := parseCronField(fields[1], 0, 23)
	if err != nil {
		return time.Time{}, fmt.Errorf("hour field: %w", err)
	}
	domSet, domRestricted, err := parseCronField(fields[2], 1, 31)
	if err != nil {
		return time.Time{}, fmt.Errorf("day-of-month field: %w", err)
	}
	monthSet, _, err := parseCronField(subst(fields[3], months), 1, 12)
	if err != nil {
		return time.Time{}, fmt.Errorf("month field: %w", err)
	}
	dowSet, dowRestricted, err := parseCronField(subst(fields[4], dows), 0, 7)
	if err != nil {
		return time.Time{}, fmt.Errorf("day-of-week field: %w", err)
	}
	if dowSet[7] {
		dowSet[0] = true
		delete(dowSet, 7)
	}
	t := after.Truncate(time.Minute).Add(time.Minute)
	for i := 0; i < 5*366*24*60; i++ {
		domOk := domSet[t.Day()]
		dowOk := dowSet[int(t.Weekday())]
		var dayOk bool
		switch {
		case domRestricted && dowRestricted:
			dayOk = domOk || dowOk // Vixie cron semantics
		case domRestricted:
			dayOk = domOk
		case dowRestricted:
			dayOk = dowOk
		default:
			dayOk = true
		}
		if dayOk && monthSet[int(t.Month())] && hourSet[t.Hour()] && minSet[t.Minute()] {
			return t, nil
		}
		t = t.Add(time.Minute)
	}
	return time.Time{}, fmt.Errorf("schedule %q has no occurrence in the next 5 years", schedule)
}

func parseCronField(spec string, min, max int) (set map[int]bool, restricted bool, err error) {
	set = map[int]bool{}
	restricted = spec != "*"
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, false, fmt.Errorf("empty list item in %q", spec)
		}
		step := 1
		base := part
		if i := strings.IndexByte(part, '/'); i >= 0 {
			base = part[:i]
			step, err = strconv.Atoi(part[i+1:])
			if err != nil || step <= 0 {
				return nil, false, fmt.Errorf("bad step in %q", part)
			}
		}
		var lo, hi int
		switch {
		case base == "*":
			lo, hi = min, max
		case strings.Contains(base, "-"):
			a, b, ok := strings.Cut(base, "-")
			if !ok {
				return nil, false, fmt.Errorf("bad range %q", part)
			}
			lo, err = strconv.Atoi(a)
			if err == nil {
				hi, err = strconv.Atoi(b)
			}
			if err != nil || lo > hi {
				return nil, false, fmt.Errorf("bad range %q", part)
			}
		default:
			v, verr := strconv.Atoi(base)
			if verr != nil {
				return nil, false, fmt.Errorf("bad value %q", part)
			}
			lo = v
			hi = v
			if strings.Contains(part, "/") {
				hi = max
			}
		}
		if lo < min || hi > max {
			return nil, false, fmt.Errorf("value out of range %d-%d in %q", min, max, part)
		}
		for v := lo; v <= hi; v += step {
			set[v] = true
		}
	}
	if len(set) == 0 {
		return nil, false, fmt.Errorf("empty field %q", spec)
	}
	return set, restricted, nil
}

// CronAction is the verb surface shared by the cronjob tool and /cronjob.
func (a *App) CronAction(action, id, name, schedule, prompt, mode string) (string, error) {
	jobs := LoadCronJobs()
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "list", "":
		if len(jobs) == 0 {
			return "No cron jobs configured. Create one with the cronjob tool or /cronjob add <schedule> <prompt>.", nil
		}
		var lines []string
		for _, j := range jobs {
			state := "enabled"
			if !j.Enabled {
				state = "paused"
			}
			last := j.LastRun
			if last == "" {
				last = "never"
			}
			lines = append(lines, fmt.Sprintf("%s · %s · %s · next %s · last %s · %s", j.ID, j.Name, j.Schedule, j.NextRun, last, state))
		}
		return strings.Join(lines, "\n"), nil
	case "create":
		if strings.TrimSpace(schedule) == "" || strings.TrimSpace(prompt) == "" {
			return "", fmt.Errorf("create needs a schedule and a prompt")
		}
		next, err := NextCronTime(schedule, time.Now())
		if err != nil {
			return "", err
		}
		job := CronJob{
			ID: NewID(), Name: strings.TrimSpace(name), Schedule: schedule,
			Prompt: prompt, Mode: mode, Enabled: true, NextRun: next.Format(time.RFC3339),
		}
		if job.Name == "" {
			job.Name = "job " + job.ID[:6]
		}
		jobs = append(jobs, job)
		if err := SaveCronJobs(jobs); err != nil {
			return "", err
		}
		return fmt.Sprintf("created cron job %s (%s): %s, next run %s", job.ID, job.Name, schedule, job.NextRun), nil
	case "remove":
		idx := cronJobByID(jobs, id)
		if idx < 0 {
			idx = cronJobByID(jobs, name)
		}
		if idx < 0 {
			return "", fmt.Errorf("no cron job %q (see cronjob list)", id)
		}
		name := jobs[idx].Name
		jobs = append(jobs[:idx], jobs[idx+1:]...)
		if err := SaveCronJobs(jobs); err != nil {
			return "", err
		}
		return "removed cron job " + name, nil
	case "pause", "resume":
		idx := cronJobByID(jobs, id)
		if idx < 0 {
			idx = cronJobByID(jobs, name)
		}
		if idx < 0 {
			return "", fmt.Errorf("no cron job %q (see cronjob list)", id)
		}
		jobs[idx].Enabled = action == "resume"
		if jobs[idx].Enabled {
			next, err := NextCronTime(jobs[idx].Schedule, time.Now())
			if err != nil {
				return "", err
			}
			jobs[idx].NextRun = next.Format(time.RFC3339)
		}
		if err := SaveCronJobs(jobs); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s cron job %s", map[bool]string{true: "resumed", false: "paused"}[jobs[idx].Enabled], jobs[idx].Name), nil
	case "run":
		return a.RunCronJobNow(id)
	default:
		return "", fmt.Errorf("unknown cronjob action %q (create, list, remove, pause, resume, run)", action)
	}
}

// fireCronJob starts one job in its own new session and returns the job
// with LastRun/NextRun updated.
func (a *App) fireCronJob(job CronJob, now time.Time) (CronJob, string, error) {
	prevActive := a.mgr.Active
	sID := a.mgr.Create("Cron: "+job.Name, a.workspaceRoot())
	sess := a.mgr.Session(sID)
	if sess == nil {
		return job, "", fmt.Errorf("could not create cron session")
	}
	mode, ok := ModeByID(job.Mode)
	if !ok {
		mode = ModeBuild
	}
	sess.PushEntry(TranscriptEntry{Kind: EntryUser, Text: job.Prompt})
	prompt := a.promptWithGoal(sess, job.Prompt)
	taskID, err := a.runtime.StartRun(sID, prompt, mode, nil)
	if err != nil {
		return job, "", err
	}
	sess.ActiveTask = taskID
	sess.Status = StatusRunning
	a.mgr.Active = prevActive // the cron run owns its tab; the operator keeps theirs

	job.LastRun = now.Format(time.RFC3339)
	next, err := NextCronTime(job.Schedule, now)
	if err != nil {
		job.Enabled = false
		job.NextRun = ""
	} else {
		job.NextRun = next.Format(time.RFC3339)
	}
	return job, fmt.Sprintf("fired cron job %q in a new session", job.Name), nil
}

// RunCronJobNow fires one job immediately.
func (a *App) RunCronJobNow(id string) (string, error) {
	jobs := LoadCronJobs()
	idx := cronJobByID(jobs, id)
	if idx < 0 {
		return "", fmt.Errorf("no cron job %q (see cronjob list)", id)
	}
	updated, summary, err := a.fireCronJob(jobs[idx], time.Now())
	if err != nil {
		return "", err
	}
	jobs[idx] = updated
	if err := SaveCronJobs(jobs); err != nil {
		return "", err
	}
	return summary, nil
}

// RunDueCronJobs fires every enabled job whose time has come. It returns
// how many fired. The scheduler goroutine calls it on a 30s tick; tests
// call it directly with a fixed clock.
func (a *App) RunDueCronJobs(now time.Time) int {
	jobs := LoadCronJobs()
	fired := 0
	changed := false
	for i := range jobs {
		if !jobs[i].Enabled {
			continue
		}
		next, err := time.Parse(time.RFC3339, jobs[i].NextRun)
		if err != nil {
			// Missing/invalid stamp: recompute from the schedule.
			if n, err2 := NextCronTime(jobs[i].Schedule, now.Add(-time.Minute)); err2 == nil {
				next = n
				jobs[i].NextRun = n.Format(time.RFC3339)
				changed = true
			} else {
				continue
			}
		}
		if next.After(now) {
			continue
		}
		updated, _, err := a.fireCronJob(jobs[i], now)
		if err != nil {
			jobs[i].Enabled = false
			changed = true
			continue
		}
		jobs[i] = updated
		fired++
		changed = true
	}
	if changed {
		_ = SaveCronJobs(jobs)
	}
	return fired
}

var cronSchedulerOnce sync.Once

// StartCronScheduler launches the 30s ticker exactly once per process.
func (a *App) StartCronScheduler() {
	cronSchedulerOnce.Do(func() {
		go func() {
			ticker := time.NewTicker(30 * time.Second)
			defer ticker.Stop()
			for range ticker.C {
				func() {
					defer func() { _ = recover() }()
					a.RunDueCronJobs(time.Now())
				}()
			}
		}()
	})
}
