package mech

import (
	"strings"
	"testing"
	"time"
)

func at(y int, m time.Month, d, h, mi int) time.Time {
	return time.Date(y, m, d, h, mi, 0, 0, time.UTC)
}

func TestNextCronTime(t *testing.T) {
	cases := []struct {
		schedule string
		after    time.Time
		want     time.Time
	}{
		{"@every 15m", at(2026, 1, 1, 10, 7), at(2026, 1, 1, 10, 22)},
		{"@hourly", at(2026, 1, 1, 10, 7), at(2026, 1, 1, 11, 0)},
		{"@daily", at(2026, 1, 1, 10, 0), at(2026, 1, 2, 0, 0)},
		{"@weekly", at(2026, 1, 1, 10, 0), at(2026, 1, 5, 0, 0)}, // Thu -> Mon
		{"@monthly", at(2026, 1, 15, 10, 0), at(2026, 2, 1, 0, 0)},
		{"0 9 * * 1-5", at(2026, 1, 2, 10, 0), at(2026, 1, 5, 9, 0)}, // Fri -> Mon
		{"*/30 9-17 * * *", at(2026, 1, 1, 10, 7), at(2026, 1, 1, 10, 30)},
		{"0 0 1 * *", at(2026, 1, 15, 0, 0), at(2026, 2, 1, 0, 0)},
		{"15 3 1 jan *", at(2026, 6, 1, 0, 0), at(2027, 1, 1, 3, 15)},
	}
	for _, c := range cases {
		got, err := NextCronTime(c.schedule, c.after)
		if err != nil {
			t.Errorf("%q: %v", c.schedule, err)
			continue
		}
		if !got.Equal(c.want) {
			t.Errorf("%q after %v = %v, want %v", c.schedule, c.after, got, c.want)
		}
	}
	for _, bad := range []string{"whenever", "61 * * * *", "@every potato", "* * * *"} {
		if _, err := NextCronTime(bad, at(2026, 1, 1, 0, 0)); err == nil {
			t.Errorf("%q accepted, want error", bad)
		}
	}
}

// The store round-trips, tool actions manage jobs, and a due job fires
// into its own session with its schedule rolled forward.
func TestCronJobsAndDueFiring(t *testing.T) {
	useTempStore(t)
	a := NewApp(NewFakeRuntime(), nil, "proj")

	out, err := a.CronAction("create", "", "Morning check", "@every 15m", "summarize the inbox", "")
	if err != nil {
		t.Fatal(err)
	}
	jobs := LoadCronJobs()
	if len(jobs) != 1 || jobs[0].Name != "Morning check" {
		t.Fatalf("jobs after create = %+v", jobs)
	}
	_ = out

	// Force the job due and fire the scheduler pass.
	jobs[0].NextRun = time.Now().Add(-time.Minute).Format(time.RFC3339)
	if err := SaveCronJobs(jobs); err != nil {
		t.Fatal(err)
	}
	if fired := a.RunDueCronJobs(time.Now()); fired != 1 {
		t.Fatalf("fired = %d, want 1", fired)
	}
	jobs = LoadCronJobs()
	if jobs[0].LastRun == "" {
		t.Fatal("job LastRun not stamped after firing")
	}
	if next, err := time.Parse(time.RFC3339, jobs[0].NextRun); err != nil || !next.After(time.Now()) {
		t.Fatalf("NextRun = %q, want a future time", jobs[0].NextRun)
	}
	found := false
	for _, s := range a.Manager().Tabs {
		if strings.Contains(s.Title, "Morning check") {
			found = true
			if len(s.Transcript) == 0 || s.Transcript[0].Text != "summarize the inbox" {
				t.Fatalf("cron session transcript = %+v", s.Transcript)
			}
		}
	}
	if !found {
		t.Fatal("no cron session was created")
	}

	lines, err := a.CronAction("list", "", "", "", "", "")
	if err != nil || !strings.Contains(lines, "Morning check") {
		t.Fatalf("list = %q, %v", lines, err)
	}
	if _, err := a.CronAction("remove", jobs[0].ID, "", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if got := LoadCronJobs(); len(got) != 0 {
		t.Fatalf("jobs after remove = %+v", got)
	}
}
