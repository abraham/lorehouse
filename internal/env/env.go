// SPDX-License-Identifier: MIT

// Package env reads typed values from environment variables. A Reader
// collects every problem instead of stopping at the first, so a bad
// configuration is reported all at once when Lorehouse starts.
package env

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Reader reads variables through getenv (os.Getenv in production). Values are
// trimmed, and an empty value counts as unset.
type Reader struct {
	getenv func(string) string
	errs   []error
}

func New(getenv func(string) string) *Reader { return &Reader{getenv: getenv} }

// Err reports every problem found so far, one per line, or nil.
func (r *Reader) Err() error { return errors.Join(r.errs...) }

// Fail records a problem with name's value, for checks across variables.
func (r *Reader) Fail(name string, err error) {
	r.errs = append(r.errs, fmt.Errorf("%s: %w", name, err))
}

func (r *Reader) raw(name string) (string, bool) {
	v := strings.TrimSpace(r.getenv(name))
	return v, v != ""
}

// Value parses name with parse, or returns def when it's unset. A value that
// doesn't parse is reported, and def is returned.
func Value[T any](r *Reader, name string, def T, parse func(string) (T, error)) T {
	v, ok := r.raw(name)
	if !ok {
		return def
	}
	out, err := parse(v)
	if err != nil {
		r.Fail(name, err)
		return def
	}
	return out
}

// Required parses name with parse, and reports it as missing when it's unset;
// hint says what it should be set to.
func Required[T any](r *Reader, name, hint string, parse func(string) (T, error)) T {
	var zero T
	if _, ok := r.raw(name); !ok {
		r.Fail(name, fmt.Errorf("required (%s)", hint))
		return zero
	}
	return Value(r, name, zero, parse)
}

// String returns name's value, or def.
func (r *Reader) String(name, def string) string {
	if v, ok := r.raw(name); ok {
		return v
	}
	return def
}

// Int returns name as an integer from lo to hi, or def.
func (r *Reader) Int(name string, def, lo, hi int) int {
	return Value(r, name, def, func(v string) (int, error) {
		n, err := strconv.Atoi(v)
		if err != nil || n < lo || n > hi {
			return 0, fmt.Errorf("must be an integer from %d to %d, got %q", lo, hi, v)
		}
		return n, nil
	})
}

// OneOf returns name, lowercased, if it's one of allowed, or def.
func (r *Reader) OneOf(name, def string, allowed ...string) string {
	return Value(r, name, def, func(v string) (string, error) {
		if v = strings.ToLower(v); slices.Contains(allowed, v) {
			return v, nil
		}
		return "", fmt.Errorf("must be %s, got %q", list(allowed), v)
	})
}

// AbsPath returns name as an absolute, cleaned path, or def.
func (r *Reader) AbsPath(name, def string) string {
	return Value(r, name, def, func(v string) (string, error) {
		if !filepath.IsAbs(v) {
			return "", fmt.Errorf("must be an absolute path, got %q", v)
		}
		return filepath.Clean(v), nil
	})
}

// Addr returns name as a listen address (host:port, the host optional), or def.
func (r *Reader) Addr(name, def string) string {
	return Value(r, name, def, ParseAddr)
}

// ParseAddr checks a listen address such as ":8080" or "127.0.0.1:9090".
func ParseAddr(v string) (string, error) {
	_, port, err := net.SplitHostPort(v)
	if err != nil {
		return "", fmt.Errorf("must be host:port, like :8080, got %q", v)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 0 || n > 65535 {
		return "", fmt.Errorf("port must be from 0 to 65535, got %q", v)
	}
	return v, nil
}

// Secret returns the contents of the file named by NAME_FILE (a Docker
// secret), or else NAME's value; "" when neither is set.
func (r *Reader) Secret(name string) string {
	if f, ok := r.raw(name + "_FILE"); ok {
		b, err := os.ReadFile(f)
		if err != nil {
			r.Fail(name+"_FILE", err)
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	return r.String(name, "")
}

func list(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " or " + words[len(words)-1]
}
