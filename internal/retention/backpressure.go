package retention

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// backpressure derives the admission signal from journal capacity and every
// assigned replica's RAM queue. Unknown capacity or a missing queue pauses.
func backpressure(c Capacity, queues []Queue, replicas []record.Launch) Backpressure {
	bp := Backpressure{Level: LevelAdmit}
	raise := func(l Level, format string, args ...any) {
		bp.Level = max(bp.Level, l)
		bp.Reasons = append(bp.Reasons, fmt.Sprintf(format, args...))
	}
	switch {
	case c.Total <= 0 || c.Used < 0 || c.Used > c.Total || c.Reserve < 0 || c.MaxRecord < 0 || c.ThrottleMargin < 0:
		raise(LevelPause, "capacity unknown or invalid: total %d, used %d", c.Total, c.Used)
	case c.Total-c.Used-c.Reserve < c.MaxRecord:
		raise(LevelPause, "reserve exhausted: %d bytes free, reserve %d, record %d", c.Total-c.Used, c.Reserve, c.MaxRecord)
	case c.Total-c.Used-c.Reserve-c.MaxRecord < c.ThrottleMargin:
		raise(LevelThrottle, "reserve near: %d bytes free, reserve %d, margin %d", c.Total-c.Used, c.Reserve, c.ThrottleMargin)
	}
	for _, r := range replicas {
		level, why := queueLevel(r, queues)
		if level != LevelAdmit {
			raise(level, "queue %x/%x: %s", r.Node[:4], r.Incarnation[:4], why)
		}
	}
	return bp
}

func queueLevel(r record.Launch, queues []Queue) (Level, string) {
	var q Queue
	found := 0
	for _, x := range queues {
		if x.Replica == r {
			q, found = x, found+1
		}
	}
	high := q.HighWater
	if high == 0 {
		high = q.Limit
	}
	switch {
	case found == 0:
		return LevelPause, "missing"
	case found > 1:
		return LevelPause, "listed more than once"
	case q.Limit <= 0 || q.Bytes < 0 || q.HighWater < 0 || q.HighWater > q.Limit:
		return LevelPause, "limit unknown or invalid"
	case q.Bytes > q.Limit:
		return LevelPause, fmt.Sprintf("%d bytes over limit %d", q.Bytes, q.Limit)
	case q.Bytes == q.Limit:
		return LevelThrottle, "full"
	case q.Bytes >= high:
		return LevelThrottle, fmt.Sprintf("%d bytes at high water %d", q.Bytes, high)
	}
	return LevelAdmit, ""
}
