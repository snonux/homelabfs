// Package csihostapi is the CSI host publication API of docs/spec/CSI-host-api.md
// (decisions D2, D5a, D6 of CSI.md; task ra5): the one server through which a
// worker's node service asks its colocated FreeBSD host to stage and publish
// canary views.
//
// It is a library. Nothing in this repository starts it, and it does no
// publication work itself: a Backend does. What it decides, in this order:
//
//  1. the connection comes from the one admitted client address, a reserved
//     source port, and fits the connection bounds;
//  2. TLS 1.3 with a client certificate of the dedicated client CA;
//  3. the certificate is the colocated worker's node service (Identity);
//  4. the request fits its size bound and arrives before its deadline, and the
//     certificate is still valid;
//  5. the bytes are one canonical request for one of the eight operations;
//  6. the volume and view are in the canary allowlist;
//  7. the fields are well formed, and the operation is not one that is always
//     refused (RequestExclusion, subtree views, and an access mode that is not of
//     the view's kind, read-only or not).
//
// Every refusal among these is a security event and never reaches the Backend.
// The worker is never a request field: it comes from the certificate alone.
//
// Wire format: one TLS connection carries requests one after another. A frame
// is a 4-byte big-endian length and that many bytes of canonical JSON, that is,
// exactly the bytes encoding/json writes for Request or Response.
package csihostapi
