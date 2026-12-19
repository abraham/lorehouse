// SPDX-License-Identifier: MIT

package settings

import (
	"os"
	"testing"
)

func TestConfigExampleIsValid(t *testing.T) {
	b, err := os.ReadFile("../../config.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	s, err := ParseYAML(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Packs) != 1 || s.Keep != 2 || s.MinFreeGB != 50 {
		t.Errorf("example = %+v", s)
	}
}
