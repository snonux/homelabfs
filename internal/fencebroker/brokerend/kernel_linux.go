package brokerend

import "golang.org/x/sys/unix"

func clockState() (int, error) { return unix.Adjtimex(&unix.Timex{}) } // no mode: it only reads
