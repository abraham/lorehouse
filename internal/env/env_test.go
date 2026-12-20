// SPDX-License-Identifier: MIT

package env

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func reader(m map[string]string) *Reader {
	return New(func(k string) string { return m[k] })
}

func TestValuesAndDefaults(t *testing.T) {
	r := reader(map[string]string{
		"S": "  hello ", "BLANK": "   ", "N": "42", "LEVEL": "WARN", "DIR": "/srv/x/", "ADDR": "127.0.0.1:9090",
	})
	if got := r.String("S", "d"); got != "hello" {
		t.Errorf("String = %q (trimmed)", got)
	}
	if got := r.String("BLANK", "d"); got != "d" {
		t.Errorf("a blank value = %q, want the default", got)
	}
	if got := r.Int("N", 1, 1, 100); got != 42 {
		t.Errorf("Int = %d", got)
	}
	if got := r.Int("UNSET", 7, 1, 100); got != 7 {
		t.Errorf("Int default = %d", got)
	}
	if got := r.OneOf("LEVEL", "info", "info", "warn"); got != "warn" {
		t.Errorf("OneOf = %q (lowercased)", got)
	}
	if got := r.AbsPath("DIR", "/data"); got != "/srv/x" {
		t.Errorf("AbsPath = %q (cleaned)", got)
	}
	if got := r.Addr("ADDR", ":8080"); got != "127.0.0.1:9090" {
		t.Errorf("Addr = %q", got)
	}
	if err := r.Err(); err != nil {
		t.Errorf("Err = %v", err)
	}
}

// Every bad value is reported, with its variable's name, not just the first.
func TestEveryProblemIsReported(t *testing.T) {
	r := reader(map[string]string{"N": "x", "BIG": "500", "LEVEL": "loud", "DIR": "data", "ADDR": "8080", "PORT": ":99999"})
	if got := r.Int("N", 3, 1, 10); got != 3 {
		t.Errorf("an invalid Int = %d, want the default", got)
	}
	r.Int("BIG", 1, 1, 100)
	r.OneOf("LEVEL", "info", "debug", "info", "warn")
	r.AbsPath("DIR", "/data")
	r.Addr("ADDR", ":8080")
	r.Addr("PORT", ":8080")
	Required(r, "NEEDED", "the thing it is", func(v string) (string, error) { return v, nil })
	err := r.Err()
	for _, want := range []string{
		`N: must be an integer from 1 to 10, got "x"`,
		`BIG: must be an integer from 1 to 100, got "500"`,
		`LEVEL: must be debug, info or warn, got "loud"`,
		`DIR: must be an absolute path, got "data"`,
		`ADDR: must be host:port`,
		`PORT: port must be from 0 to 65535`,
		`NEEDED: required (the thing it is)`,
	} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Err() = %v, want it to mention %q", err, want)
		}
	}
}

func TestRequiredAndValue(t *testing.T) {
	r := reader(map[string]string{"N": "5", "BAD": "x"})
	parse := func(v string) (int, error) { return strconv.Atoi(v) }
	if got := Required(r, "N", "a number", parse); got != 5 {
		t.Errorf("Required = %d", got)
	}
	if got := Value(r, "UNSET", 9, parse); got != 9 {
		t.Errorf("Value default = %d", got)
	}
	if got := Value(r, "BAD", 9, parse); got != 9 {
		t.Errorf("Value of a bad value = %d, want the default", got)
	}
	if err := r.Err(); err == nil || !strings.Contains(err.Error(), "BAD: ") || strings.Contains(err.Error(), "UNSET") {
		t.Errorf("Err = %v, want only BAD reported", err)
	}
}

func TestSecret(t *testing.T) {
	file := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(file, []byte("s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := reader(map[string]string{"A_FILE": file, "A": "ignored", "B": "plain", "C_FILE": "/nope"})
	if got := r.Secret("A"); got != "s3cret" {
		t.Errorf("Secret from a file = %q (the file wins, trimmed)", got)
	}
	if got := r.Secret("B"); got != "plain" {
		t.Errorf("Secret from the variable = %q", got)
	}
	if got := r.Secret("D"); got != "" {
		t.Errorf("unset secret = %q", got)
	}
	r.Secret("C")
	if err := r.Err(); err == nil || !strings.Contains(err.Error(), "C_FILE: ") || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("unreadable secret file: %v", err)
	}
}
