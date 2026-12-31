package record

import (
	"reflect"
	"sync"
)

// What the walk of wire.go needs to know of a type: the fields of a struct with their rules, and the least bytes of a value. It
// never changes in a process, and to ask reflect for it at each value was half the time of a decode. A long journal is decoded whole
// in each step of a takeover, while the volume is closed (docs/spec/Takeover/13-building-the-messages.md, "What a report takes").

// fieldPlan is one field of a struct.
type fieldPlan struct {
	name       string
	tag        string // of `wire`
	since      uint64 // the first version that has it, 0 for all
	tail, skip bool
}

var (
	structPlans sync.Map // reflect.Type to []fieldPlan
	minimums    sync.Map // reflect.Type to int
	tagRules    sync.Map // tagKey to limits; only tags of fields and of this package's code
)

type tagKey struct {
	tag        string
	defaultMax uint64
}

// planOf gives the fields of the struct type t.
func planOf(t reflect.Type) []fieldPlan {
	if p, ok := structPlans.Load(t); ok {
		return p.([]fieldPlan)
	}
	out := make([]fieldPlan, t.NumField())
	for i := range out {
		f := t.Field(i)
		tag := f.Tag.Get("wire")
		if t == reflect.TypeFor[Principal]() && f.Name == "Subject" {
			tag = "min=1,max=1024"
		}
		out[i] = fieldPlan{name: f.Name, tag: tag, tail: tag == "tail", skip: tag == "-"}
		switch tag {
		case "since=2":
			out[i].since = 2
		case "since=3":
			out[i].since = 3
		}
	}
	structPlans.Store(t, out)
	return out
}

// rules is parseRules, kept.
func rules(tag string, defaultMax uint64) limits {
	if tag == "" {
		return limits{max: defaultMax}
	}
	key := tagKey{tag, defaultMax}
	if l, ok := tagRules.Load(key); ok {
		return l.(limits)
	}
	l := parseRules(tag, defaultMax)
	tagRules.Store(key, l)
	return l
}

// minimum is the least that a value of type t takes.
func minimum(t reflect.Type) int {
	if n, ok := minimums.Load(t); ok {
		return n.(int)
	}
	n := leastOf(t)
	minimums.Store(t, n)
	return n
}
