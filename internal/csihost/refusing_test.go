package csihost

import (
	"context"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/nfsfront"
)

// TestRefusingIsToldFirst (task mc5): what only this daemon's memory holds is told before the
// export's answer changes and before anything is written, so that a kill a moment later
// cannot hide it.
func TestRefusingIsToldFirst(t *testing.T) {
	for _, c := range []struct {
		name, reason string
		refuse       func(*host)
	}{
		{"another worker's claim, seen while it serves", "claim", func(h *host) { h.lose(); h.find(false) }},
		{"the same, and the mark cannot be written", "claim", func(h *host) { h.lose(); h.kill.left = 1; h.find(false) }},
		{"the record store fails", "record store", func(h *host) {
			h.kill.left = 1
			_, _ = h.Publish(h.t.Context(), h.publish(boot1, h.claim().Stage))
		}},
		{"a panic", "panic", func(h *host) {
			h.drop = func(context.Context) error { panic("synthetic") }
			_ = h.unstage(boot1, h.claim().Stage)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHost(t)
			h.mustSettle()
			h.mustStage(boot1)
			var told []string
			h.c.Refusing = func(reason string) {
				if len(told) == 0 {
					_, _, failed, broken := h.view()
					if failed || broken || h.marked() || h.lost.Load() != 0 {
						t.Error("told too late")
					}
					if c.reason == "claim" && h.gate.ClaimState() != nfsfront.ClaimCurrent {
						t.Error("told after the export was withdrawn")
					}
				}
				told = append(told, reason)
			}
			c.refuse(h)
			if len(told) == 0 || !strings.Contains(told[0], c.reason) {
				t.Errorf("told %q, want %q first", told, c.reason)
			}
		})
	}
}

// TestRefusingAtTheFirstLook: a daemon is ready before it first reads its claim. If the claim
// is another's by then, this daemon never served the stage, and says so as well.
func TestRefusingAtTheFirstLook(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	h.mustStage(boot1)
	h.lose()
	h.start()
	var told []string
	h.c.Refusing = func(reason string) {
		if len(told) == 0 && (h.marked() || h.lost.Load() != 0) {
			t.Error("told too late")
		}
		told = append(told, reason)
	}
	h.find(true)
	h.want("first look", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
	if len(told) == 0 || !strings.Contains(told[0], "claim") {
		t.Error("told", told)
	}
}

// TestNotRefusing: a daemon that would serve again by itself has nothing to tell, since the
// next one is in the same place. That is a claim that nobody else is known to have had, and a
// claim store that does not answer. Nor has one whose guest unmounts.
func TestNotRefusing(t *testing.T) {
	for name, doubt := range map[string]func(*host){
		"store down":  func(h *host) { loseStore(h.t, h) },
		"key missing": func(h *host) { loseKey(h.t, h) },
		"unstaged": func(h *host) {
			if err := h.unstage(boot1, h.claim().Stage); err != nil {
				h.t.Fatal(err)
			}
		},
		"restart": func(h *host) {
			told := h.c.Refusing
			h.start()
			h.c.Refusing = told
			h.mustSettle()
		},
	} {
		h := newHost(t)
		h.mustSettle()
		h.mustStage(boot1)
		h.c.Refusing = func(reason string) { t.Errorf("%s: told %q", name, reason) }
		doubt(h)
	}
}
