package main

import (
	"errors"
	"strings"
	"testing"
)

// clearSwitchEnv blanks the env vars loadConfig reads for the permissive
// switches, so a developer's shell cannot change which error a test sees.
func clearSwitchEnv(t *testing.T) {
	t.Helper()
	t.Setenv("SEP2_STOMP_ALLOW_PLAINTEXT", "")
	t.Setenv("SEP2_ADMIN_UI_ALLOW_NON_LOOPBACK", "")
	t.Setenv("SEP2_NOTIFICATION_ALLOW_LOOPBACK", "")
}

// Go's flag package parses "-flag false" as the bare switch plus a
// positional "false", so loadConfig must refuse any leftover argument.
func TestLoadConfigRefusesPositionalArgs(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantFlag string // flag named in the message, "" when none is known
		wantPos  string
	}{
		{"loopback switch with space-separated false", []string{"-sep2-notification-allow-loopback", "false"}, "-sep2-notification-allow-loopback", "position 2"},
		{"plaintext switch with space-separated false", []string{"-stomp-allow-plaintext", "false"}, "-stomp-allow-plaintext", "position 2"},
		{"non-loopback admin switch with space-separated false", []string{"-admin-ui-allow-non-loopback", "false"}, "-admin-ui-allow-non-loopback", "position 2"},
		{"unrelated stray argument", []string{"stray"}, "", "position 1"},
		{"stray argument after a string flag", []string{"-sep2-server-addr=x.example:8443", "extra"}, "-sep2-server-addr", "position 2"},
		{"version with a stray argument", []string{"-version", "extra"}, "-version", "position 2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearSwitchEnv(t)
			cfg, err := loadConfig(tc.args)
			if err == nil {
				t.Fatalf("loadConfig(%v) returned nil error; AllowLoopback=%v AllowPlaintext=%v AdminNonLoopback=%v",
					tc.args, cfg.SEP2NotificationAllowLoopback, cfg.AllowPlaintext, cfg.SEP2AdminUIAllowNonLoopback)
			}
			if errors.Is(err, errVersionRequested) {
				t.Fatalf("loadConfig(%v) returned errVersionRequested; a stray argument must be refused", tc.args)
			}
			msg := err.Error()
			if !strings.Contains(msg, tc.wantPos) {
				t.Errorf("error %q does not name %q", msg, tc.wantPos)
			}
			if tc.wantFlag != "" && !strings.Contains(msg, tc.wantFlag) {
				t.Errorf("error %q does not name the preceding flag %q", msg, tc.wantFlag)
			}
			if !strings.Contains(msg, "-flag=value") {
				t.Errorf("error %q does not point at the -flag=value form", msg)
			}
		})
	}
}

// The stray word after "-flag=" can be a secret typed with a stray space;
// the refusal must name where it sits, never what it says.
func TestLoadConfigRefusalDoesNotEchoArgument(t *testing.T) {
	const secret = "s3cr3t-Value-9f2c"
	for _, flagName := range []string{"-admin-ui-key=", "-stomp-password=", "-sep2-registration-pin="} {
		t.Run(flagName, func(t *testing.T) {
			clearSwitchEnv(t)
			_, err := loadConfig([]string{flagName, secret})
			if err == nil {
				t.Fatalf("loadConfig(%q, secret) returned nil error", flagName)
			}
			if strings.Contains(err.Error(), secret) {
				t.Errorf("error %q echoes the stray argument", err.Error())
			}
		})
	}
}

// Each switch is enabled through its env var, so an explicit =false on the
// command line is the only thing that can turn it off.
func TestLoadConfigBoolEqualsFalseDisablesSwitch(t *testing.T) {
	cases := []struct {
		name string
		env  string
		arg  string
		got  func(config) bool
	}{
		{"plaintext", "SEP2_STOMP_ALLOW_PLAINTEXT", "-stomp-allow-plaintext=false", func(c config) bool { return c.AllowPlaintext }},
		{"non-loopback admin", "SEP2_ADMIN_UI_ALLOW_NON_LOOPBACK", "-admin-ui-allow-non-loopback=false", func(c config) bool { return c.SEP2AdminUIAllowNonLoopback }},
		{"notification loopback", "SEP2_NOTIFICATION_ALLOW_LOOPBACK", "-sep2-notification-allow-loopback=false", func(c config) bool { return c.SEP2NotificationAllowLoopback }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearSwitchEnv(t)
			t.Setenv(tc.env, "true")
			base, err := loadConfig(nil)
			if err != nil {
				t.Fatalf("loadConfig(nil): %v", err)
			}
			if !tc.got(base) {
				t.Fatalf("control: %s=true did not enable the switch", tc.env)
			}
			cfg, err := loadConfig([]string{tc.arg})
			if err != nil {
				t.Fatalf("loadConfig(%q): %v", tc.arg, err)
			}
			if tc.got(cfg) {
				t.Errorf("%s did not disable the switch with %s set true", tc.arg, tc.env)
			}
		})
	}
}

// A secret flag's value may itself start with "-"; the stray word that
// follows must not make the refusal echo that value as a "flag" name.
func TestLoadConfigRefusalDoesNotEchoDashLeadingValue(t *testing.T) {
	const secret = "-Sup3rSecretKey99"
	for _, flagName := range []string{"-admin-ui-key", "-stomp-password", "-sep2-registration-pin"} {
		t.Run(flagName, func(t *testing.T) {
			clearSwitchEnv(t)
			_, err := loadConfig([]string{flagName, secret, "extra"})
			if err == nil {
				t.Fatalf("loadConfig(%q, secret, extra) returned nil error", flagName)
			}
			msg := err.Error()
			if strings.Contains(msg, secret) {
				t.Errorf("error %q echoes the flag value", msg)
			}
			if !strings.Contains(msg, "position 3") {
				t.Errorf("error %q does not name position 3", msg)
			}
		})
	}
}
