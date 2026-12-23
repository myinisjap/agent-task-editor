package health

import (
	"strings"
	"testing"
	"time"
)

func TestAutoBackupCheck_Status(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	base := Input{BackupDir: "/b", BackupInterval: time.Hour, BackupKeep: 7, Now: now}

	cases := []struct {
		name   string
		st     *BackupStatus
		want   Status
		detail string
	}{
		{"no scheduler", nil, StatusOK, "writing snapshots"},
		{"new install", &BackupStatus{Started: ago(time.Minute)}, StatusOK, "No backup yet"},
		{"recent success", &BackupStatus{LastSuccess: ago(30 * time.Minute), Started: ago(5 * time.Hour)}, StatusOK, "Last backup 30 min ago"},
		{"last failed", &BackupStatus{LastSuccess: ago(30 * time.Minute), LastFailure: ago(10 * time.Minute), LastError: "disk is full"}, StatusError, "failed 10 min ago: disk is full"},
		{"failed never succeeded", &BackupStatus{LastFailure: ago(time.Minute), LastError: "x"}, StatusError, "No backup has succeeded yet"},
		{"failure then success", &BackupStatus{LastFailure: ago(2 * time.Hour), LastSuccess: ago(time.Hour)}, StatusOK, "Last backup 1 h ago"},
		{"overdue", &BackupStatus{LastSuccess: ago(3 * time.Hour)}, StatusError, "Backup overdue"},
		{"within slack", &BackupStatus{LastSuccess: ago(time.Hour + 14*time.Minute)}, StatusOK, "Last backup"},
		{"past slack", &BackupStatus{LastSuccess: ago(time.Hour + 16*time.Minute)}, StatusError, "Backup overdue"},
		{"never since start", &BackupStatus{Started: ago(3 * time.Hour)}, StatusError, "since the server started"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := base
			in.BackupStatus = tc.st
			c := autoBackupCheck(in)
			if c.Status != tc.want || !strings.Contains(c.Detail, tc.detail) {
				t.Fatalf("got %s %q, want %s containing %q", c.Status, c.Detail, tc.want, tc.detail)
			}
		})
	}
}

func TestCheckIDForProvider(t *testing.T) {
	for _, p := range providerCheckOrder {
		id, ok := CheckIDForProvider(p)
		if !ok {
			t.Fatalf("no id for %s", p)
		}
		c, _ := ProviderCheck(p, Input{}, DefaultDeps())
		if c.ID != id {
			t.Errorf("%s: id %q != check id %q", p, id, c.ID)
		}
	}
}
