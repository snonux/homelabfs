// Package hostreg installs the enrolled host emergency registry in a daemon
// process (EW1b, task e65, step C2; docs/design/Emergency-EW1b-plan.md,
// docs/spec/Administration.md "EW1 daemon dispatch").
//
// It loads the operator's binding file and opens the registry read-only:
// no frontier signer and no approval verifier, so no CAS can succeed and
// every approval is refused. It never enrolls, never reconciles and never
// creates a file or a directory: a missing binding, directory or pointer
// refuses the start ("no missing-file initialization is allowed on boot").
//
// The binding file is homelabfs.emergency-binding/1, one strict canonical
// JSON object of at most 16 KiB. It holds the enrollment identity, the
// frontier public key, the four directories and the broker pins. It holds
// no private key.
package hostreg
