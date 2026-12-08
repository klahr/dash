package main

import (
	"testing"
	"time"
)

func TestEnvInt(t *testing.T) {
	for _, c := range []struct {
		v       string
		want    int
		wantErr bool
	}{
		{"", 7, false},
		{"3", 3, false},
		{"0", 0, false},
		{"-1", 7, true},
		{"x", 7, true},
	} {
		t.Setenv("DASH_TEST_ENV_INT", c.v)
		got, err := envInt("DASH_TEST_ENV_INT", 7, 0)
		if got != c.want || (err != nil) != c.wantErr {
			t.Errorf("envInt(%q) = %d, %v; want %d, error %v", c.v, got, err, c.want, c.wantErr)
		}
	}
}

func TestEnvDuration(t *testing.T) {
	for _, c := range []struct {
		v       string
		min     time.Duration
		want    time.Duration
		wantErr bool
	}{
		{"", 0, time.Hour, false},
		{"30s", 0, 30 * time.Second, false},
		{"0s", 0, time.Hour, true},
		{"-5m", 0, time.Hour, true},
		{"soon", 0, time.Hour, true},
		{"30s", time.Minute, time.Hour, true},
		{"2m", time.Minute, 2 * time.Minute, false},
	} {
		t.Setenv("DASH_TEST_ENV_DURATION", c.v)
		got, err := envDuration("DASH_TEST_ENV_DURATION", time.Hour, c.min)
		if got != c.want || (err != nil) != c.wantErr {
			t.Errorf("envDuration(%q, min %s) = %s, %v; want %s, error %v", c.v, c.min, got, err, c.want, c.wantErr)
		}
	}
}

func TestBackupSchedule(t *testing.T) {
	t.Setenv("DASH_BACKUP_EVERY", "")
	t.Setenv("DASH_BACKUP_KEEP", "")
	if every, keep, err := backupSchedule(0, -1); err != nil || every != 24*time.Hour || keep != 7 {
		t.Errorf("defaults = %s, %d, %v", every, keep, err)
	}
	if _, _, err := backupSchedule(time.Second, -1); err == nil {
		t.Error("-backup-every 1s: want an error")
	}
	t.Setenv("DASH_BACKUP_EVERY", "30s")
	if _, _, err := backupSchedule(0, -1); err == nil {
		t.Error("DASH_BACKUP_EVERY=30s: want an error")
	}
	t.Setenv("DASH_BACKUP_EVERY", "1h")
	t.Setenv("DASH_BACKUP_KEEP", "0")
	if every, keep, err := backupSchedule(0, -1); err != nil || every != time.Hour || keep != 0 {
		t.Errorf("from the environment = %s, %d, %v", every, keep, err)
	}
}

func TestLockoutConfigEnv(t *testing.T) {
	t.Setenv("DASH_LOGIN_MAX_FAILURES", "0")
	if _, err := lockoutConfig(-1, -1, 0); err == nil {
		t.Error("DASH_LOGIN_MAX_FAILURES=0: want an error")
	}
	t.Setenv("DASH_LOGIN_MAX_FAILURES", "4")
	t.Setenv("DASH_LOGIN_GLOBAL_FAILURES", "")
	t.Setenv("DASH_LOGIN_WINDOW", "10m")
	l, err := lockoutConfig(-1, -1, 0)
	if err != nil || l.PerIP != 4 || l.Window != 10*time.Minute {
		t.Errorf("from the environment = %+v, %v", l, err)
	}
	if _, err := lockoutConfig(0, -1, 0); err == nil {
		t.Error("-login-max-failures 0: want an error")
	}
}

// -low-priority (or $DASH_LOW_PRIORITY): on unless it says off.
func TestOnOff(t *testing.T) {
	for _, c := range []struct {
		v        string
		def, out bool
	}{
		{"", true, true},
		{"off", true, false},
		{"0", true, false},
		{"False", true, false},
		{"no", true, false},
		{"on", false, true},
		{" on ", false, true},
		{"  ", true, true},
		{"1", false, true},
		{"maybe", true, true},
		{"maybe", false, false},
	} {
		if got := onOff("-low-priority", c.v, c.def); got != c.out {
			t.Errorf("onOff(%q, %v) = %v, want %v", c.v, c.def, got, c.out)
		}
	}
}
