package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func writeCfg(t *testing.T, y string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "repos.yaml")
	if err := os.WriteFile(p, []byte(y), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestVersionFlag(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"--version"}, env(nil), &out, &out); code != 0 || strings.TrimSpace(out.String()) != "dev" {
		t.Fatalf("code=%d out=%q", code, out.String())
	}
}

func TestInvalidConfigExitsWithUsageCode(t *testing.T) {
	var out, errb bytes.Buffer
	p := writeCfg(t, "repos: {a: {visibility: nope}}")
	code := run([]string{"--config", p}, env(map[string]string{"GH_PROVISION_TOKEN": "tok_secret_value"}), &out, &errb)
	if code != 2 || !strings.Contains(errb.String(), "github_owner") || !strings.Contains(errb.String(), "visibility") {
		t.Fatalf("code=%d stderr=%s", code, errb.String())
	}
}

func TestMissingTokenFailsBeforeAnyNetwork(t *testing.T) {
	var out, errb bytes.Buffer
	p := writeCfg(t, "defaults: {github_owner: me}\nrepos: {a: {}}")
	code := run([]string{"--config", p, "--dry-run"}, env(nil), &out, &errb)
	if code != 2 || !strings.Contains(errb.String(), "GH_PROVISION_TOKEN is not set") {
		t.Fatalf("code=%d stderr=%s", code, errb.String())
	}
}

func TestBadFlag(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"--nope"}, env(nil), &out, &out); code != 2 {
		t.Fatalf("code = %d", code)
	}
}

func TestTokenNeverAppearsInOutput(t *testing.T) {
	var out, errb bytes.Buffer
	const tok = "ghp_THISMUSTNEVERLEAK"
	// Unreachable API: every failure message must still be free of the token.
	p := writeCfg(t, "defaults: {github_owner: me}\nrepos: {a: {}}")
	code := run([]string{"--config", p, "--dry-run"},
		env(map[string]string{"GH_PROVISION_TOKEN": tok, "GITHUB_API_URL": "http://127.0.0.1:1/"}), &out, &errb)
	if code != 1 {
		t.Fatalf("code = %d\n%s", code, errb.String())
	}
	if strings.Contains(out.String()+errb.String(), tok) {
		t.Fatal("token leaked into output")
	}
}
