// SPDX-License-Identifier: MIT

package metrics

import (
	"testing"
	"time"
)

func TestLastRunGaugesAppearAfterTheFirstRun(t *testing.T) {
	m := New()
	has := func() bool {
		mfs, err := m.reg.Gather()
		if err != nil {
			t.Fatal(err)
		}
		for _, mf := range mfs {
			if mf.GetName() == "lorehouse_update_last_run_success" {
				return true
			}
		}
		return false
	}
	if has() {
		t.Error("last-run success exported before any run")
	}
	m.RunFinished(true, time.Now())
	m.RunFinished(false, time.Now())
	if !has() {
		t.Error("last-run success missing after a run")
	}
}
