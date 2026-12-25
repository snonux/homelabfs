package main

import (
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/brokershow"
)

// The runbook names these numbers.
func TestExitCode(t *testing.T) {
	for err, want := range map[error]int{
		errors.New("x"):                                  1,
		brokershow.StatusOpen:                            3,
		brokershow.StatusRecords:                         4,
		fmt.Errorf("wrapped: %w", brokershow.StatusCopy): 5,
	} {
		if got := exitCode(err); got != want {
			t.Errorf("%v: %d, want %d", err, got, want)
		}
	}
}
