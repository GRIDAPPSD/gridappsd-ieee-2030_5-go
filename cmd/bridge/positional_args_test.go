package main

import (
	"strings"
	"testing"
)

// Go's flag package parses "-flag false" as the bare switch plus a
// positional "false", so loadConfig must refuse any leftover argument.
func TestLoadConfigRefusesPositionalArgs(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		wantArg string
	}{
		{"loopback switch with space-separated false", []string{"-sep2-notification-allow-loopback", "false"}, "false"},
		{"plaintext switch with space-separated false", []string{"-stomp-allow-plaintext", "false"}, "false"},
		{"non-loopback admin switch with space-separated false", []string{"-admin-ui-allow-non-loopback", "false"}, "false"},
		{"unrelated stray argument", []string{"stray"}, "stray"},
		{"stray argument after a string flag", []string{"-sep2-server-addr=x.example:8443", "extra"}, "extra"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := loadConfig(tc.args)
			if err == nil {
				t.Fatalf("loadConfig(%v) returned nil error; AllowLoopback=%v AllowPlaintext=%v AdminNonLoopback=%v",
					tc.args, cfg.SEP2NotificationAllowLoopback, cfg.AllowPlaintext, cfg.SEP2AdminUIAllowNonLoopback)
			}
			msg := err.Error()
			if !strings.Contains(msg, `"`+tc.wantArg+`"`) {
				t.Errorf("error %q does not name the argument %q", msg, tc.wantArg)
			}
			if !strings.Contains(msg, "-flag=value") {
				t.Errorf("error %q does not point at the -flag=value form", msg)
			}
		})
	}
}

func TestLoadConfigBoolEqualsFalseDisablesSwitch(t *testing.T) {
	t.Setenv("SEP2_STOMP_ALLOW_PLAINTEXT", "")
	t.Setenv("SEP2_ADMIN_UI_ALLOW_NON_LOOPBACK", "")
	t.Setenv("SEP2_NOTIFICATION_ALLOW_LOOPBACK", "")
	cfg, err := loadConfig([]string{
		"-sep2-notification-allow-loopback=false",
		"-stomp-allow-plaintext=false",
		"-admin-ui-allow-non-loopback=false",
	})
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.SEP2NotificationAllowLoopback || cfg.AllowPlaintext || cfg.SEP2AdminUIAllowNonLoopback {
		t.Errorf("switches not disabled: loopback=%v plaintext=%v nonloopback=%v",
			cfg.SEP2NotificationAllowLoopback, cfg.AllowPlaintext, cfg.SEP2AdminUIAllowNonLoopback)
	}
}
