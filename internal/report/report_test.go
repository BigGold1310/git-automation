package report

import (
	"bytes"
	"strings"
	"testing"
)

func TestRedact(t *testing.T) {
	got := Redact("token ghp_abcdef123 and again ghp_abcdef123, short x", "ghp_abcdef123", "x", "")
	if strings.Contains(got, "ghp_abcdef123") {
		t.Errorf("secret leaked: %s", got)
	}
	if !strings.Contains(got, "short x") {
		t.Errorf("secrets shorter than the minimum must not be masked: %s", got)
	}
}

func TestRedactingWriter(t *testing.T) {
	var buf bytes.Buffer
	w := NewRedactingWriter(&buf, "supersecret")
	n, err := w.Write([]byte("Authorization: Bearer supersecret\n"))
	if err != nil || n != len("Authorization: Bearer supersecret\n") {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if strings.Contains(buf.String(), "supersecret") || !strings.Contains(buf.String(), "***") {
		t.Errorf("output = %q", buf.String())
	}
}

func TestTable(t *testing.T) {
	var buf bytes.Buffer
	Table(&buf, []string{"github"}, []Row{{Repo: "app", Cells: []string{"create ok"}}, {Repo: "lib", Cells: []string{"noop"}}})
	out := buf.String()
	for _, want := range []string{"REPO", "GITHUB", "app", "create ok", "lib", "noop"} {
		if !strings.Contains(out, want) {
			t.Errorf("table missing %q:\n%s", want, out)
		}
	}
}
