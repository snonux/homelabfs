package fsservice_test

import (
	"git.buetow.org/homelabfs/internal/checkpoint/startproof"
	"git.buetow.org/homelabfs/internal/fsservice"
)

func init() { fsservice.ForStartproof(startproof.Make, startproof.ErrNoPlace) }
