// Package sshexec is the host side (SSH or local call, ACPI) of the
// native-vm-stop-v1 fence policy (task s15;
// docs/spec/Takeover/09-v1-authority-and-fence.md, "SSH executor and enrolment
// (s15)"). Nothing in the daemon imports it.
//
// The host helper hfs-fence-host.sh runs on f3 behind an SSH forced command
// and knows four verbs for hfs-test0, hfs-test1 and hfs-test2 only. Client
// speaks its protocol over pinned SSH, or on f3 itself without ssh (NewLocal,
// for the broker process; no command uses it yet). Preflight reads the exact
// identities and builds an Enrolment, or refuses. Executor implements
// fencebroker.Executor over one Enrolment. Exercise drives one bounded stop
// for the isolated lab exercise and never yields a fence proof.
//
// Everything fails closed. A timeout, a lost connection, a truncated or
// unexpected reply, a changed identity, a lost supervisor or any other
// ambiguity is an error or a negative observation, never an exit. Positive
// completion needs the kernel's exit event of the enrolled bhyve process,
// received by the supervisor armed while it ran, with bhyve's power-off
// status.
//
// An Executor additionally needs an enrolment with a proven launch guard. The
// guard (package launchguard, command "hfs-fence launch" on f3) exists, but it
// is off on every launch path, so the helper reports none and New refuses every
// enrolment made today: only the exercise can run.
package sshexec
