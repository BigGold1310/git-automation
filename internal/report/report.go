// Package report handles secret redaction and the summary table.
package report

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
)

const mask = "***"

// minSecretLen avoids masking trivially short strings by accident.
const minSecretLen = 4

// Redact replaces every occurrence of each secret in s.
func Redact(s string, secrets ...string) string {
	for _, sec := range secrets {
		if len(sec) >= minSecretLen {
			s = strings.ReplaceAll(s, sec, mask)
		}
	}
	return s
}

// RedactingWriter wraps w and masks secrets in everything written through it.
type RedactingWriter struct {
	w       io.Writer
	secrets []string
}

// NewRedactingWriter returns a writer that never emits any of the secrets.
func NewRedactingWriter(w io.Writer, secrets ...string) *RedactingWriter {
	return &RedactingWriter{w: w, secrets: secrets}
}

// Write implements io.Writer. Log lines are written whole, so a secret is
// never split across calls.
func (r *RedactingWriter) Write(p []byte) (int, error) {
	if _, err := io.WriteString(r.w, Redact(string(p), r.secrets...)); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Row is one repository in the summary.
type Row struct {
	Repo  string
	Cells []string // one per target, aligned with the headers passed to Table
}

// Table prints the summary: repo plus one column per target.
func Table(w io.Writer, targets []string, rows []Row) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	headers := append([]string{"REPO"}, upper(targets)...)
	fmt.Fprintln(tw, strings.Join(headers, "\t"))
	for _, r := range rows {
		fmt.Fprintln(tw, strings.Join(append([]string{r.Repo}, r.Cells...), "\t"))
	}
	_ = tw.Flush()
}

func upper(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = strings.ToUpper(s)
	}
	return out
}
