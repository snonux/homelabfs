# ra5: CSI host publication API server

Branch `claude/csi-host-publication-api-ept6ug`, code commit `ce65d3e`. This
report is a separate last commit: drop it at merge (`doc_index.py check` fails
while it is there, because it is not in `docs/Index.md`). `uname -n`: `vm`.

## What changed

- **`internal/csihostapi`** (new): `New(Config)`, `ListenAndServe(ctx)`, the `Backend`
  interface and the wire types. Length-prefixed canonical JSON over TLS 1.3.
  Exactly eight operations. No importer; nothing starts it.
- **`internal/csirecord`**: `check` became the exported `Check` on `Authority`,
  `StageRequest`, `StageRef`, `PublishRequest`. No behaviour change.
- **`internal/secevent`**: eight `hostapi-*` reasons.
- **Docs**: CSI.md (Host API security, Open), CSI-records.md, Coordination.md (claim key
  `/homelabfs/v1/clusters/<cluster>/claims/<volume>` and what the API can do to it),
  Security.md (SEC06, SEC07, security events), Canary-volumes.md, Code-tour.md, Index.md.

## Trust decisions for the reviewer

1. **Who the caller is** comes from the certificate alone: exactly one URI
   `homelabfs-csi://<cluster>/node/<worker>`, no DNS/IP/email name, only client-auth
   usage, not a CA. Anything the client CA signs in that form is trusted. A wrong
   worker is refused inside the handshake, before a request byte is read.
2. **One client CA** (`Config.ClientCA`); a missing one is refused, so Go's fallback to
   the system CAs cannot happen. No session resumption.
3. **Expiry** of the whole chain is checked again for each request on an open connection.
4. **No revocation list.** To revoke, restart the API with a new client CA.
5. **The client address** is checked before TLS. It is only a filter, not an identity.
   The source port is not checked.
6. **Order**: address and bounds, certificate, size, deadline and expiry, canonical form,
   operation, allowlist, fields, always-refused operations, backend.
7. **A foreign view** gets one answer whether or not it exists.
8. **`ClaimStatus`** shows the other worker's name, its stage number and the count of
   unproven stages; not its view, boot ID or record store.
9. **`Status`** shows this worker's own pod UIDs and target paths for the asked view.
10. **`RequestExclusion` always refused; `ExclusionStatus` always `none`.** `Backend` has no
    exclusion method, so no backend can turn it on.
11. **RO and subtree views** can be listed but are refused for Stage and Publish (D8).
12. **The backend is trusted** for ServingReady, comparing the authority, the claim,
    revoking before release, and for being worker `Config.Worker`'s. The server checks
    only that an export is on its own address and that a stage or claim is the one asked for.
13. **Error text never leaves the host**; internal errors go to `Config.Log`.
14. **Only the server's own refusals are security events.** `claim-held` or "not ready"
    are not: kubelet retries them and they would crowd out the others.
15. **Events carry no worker name** (an event cannot hold a string); peer is zero.
16. **Handshakes have their own bound (4)**, so callers without a certificate cannot take
    the 8 connections. They can still delay new connections from the same guest.
17. **Deadline or stop never cancels a call because the caller left**; shutdown waits for
    running calls (at most 30 s if the backend obeys its deadline).

## Decisions taken (safest default)

- Own small framing instead of `net/http`: `net/http` answers malformed requests itself,
  before any handler, so they could not be logged as events.
- "Expired requests" means: expired certificate, or a request that missed the 30 s
  deadline. Requests carry no timestamp, because host and guest share no clock.
- Stage, Unstage, Publish and Unpublish carry the authority read with `Status`.
- Bounds are constants, not configuration.
- Certificates and keys are passed in; the package reads no file.

## Proof

```
$ go test -race -count=1 ./internal/csihostapi ./internal/csirecord ./internal/secevent ./internal/transport ./internal/replication/authz
ok  	git.buetow.org/homelabfs/internal/csihostapi	5.503s
ok  	git.buetow.org/homelabfs/internal/csirecord	43.541s
ok  	git.buetow.org/homelabfs/internal/secevent	1.052s
ok  	git.buetow.org/homelabfs/internal/transport	3.323s
ok  	git.buetow.org/homelabfs/internal/replication/authz	1.749s
$ go test -race -count=15 ./internal/csihostapi          # before two lint-only test edits
ok  	git.buetow.org/homelabfs/internal/csihostapi	36.126s
$ go test -run '^$' -fuzz FuzzHostAPIRequest -fuzztime 20s -parallel 2 ./internal/csihostapi
ok  	git.buetow.org/homelabfs/internal/csihostapi	21.041s
$ go build ./... && go vet ./...                          # ok
$ GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 go build ./...   # ok
$ golangci-lint run (the three changed packages)          # 0 issues
$ check_readme_size, check_doc_size --base HEAD, doc_index check, check_links --live, unittest   # OK
```

Default path unchanged: no package imports `csihostapi`, and `go list -deps ./cmd/homelabfs`
contains neither `csihostapi` nor `csirecord`. The daemon does link `secevent`, which only
gained constants and names. The full `go test ./...` was not run.

**Red first: not done in the strict sense.** The server was written before its tests.
Instead, each guard was removed in turn (`go test -overlay`) and the tests run; all 24
went red:

| Guard removed | Red |
|---|---|
| client address | TestSECHostAPIClientAddress |
| certificate required | TestSECHostAPICertificates |
| chain verification | the run hangs: `verifyWorker` then refuses every connection, valid ones too |
| TLS 1.3 minimum | TestSECHostAPINeedsTLS13 |
| worker identity; other names; not a CA; usage (4 runs) | TestSECHostAPICertificates |
| expiry on an open connection | TestSECHostAPICertificateExpiresOnOpenConnection |
| size bound | TestSECHostAPIOversize |
| read deadline; late request (2 runs) | TestSECHostAPIExpiredRequest |
| idle bound | TestIdleConnectionIsClosed |
| connection bound; handshake timeout (2 runs) | TestSECHostAPIConnectionBounds |
| canonical form | TestSECHostAPIMalformed |
| allowlist | TestSECHostAPIViewAllowlist |
| field checks | TestSECHostAPIMalformed and two more |
| exclusion refusal | TestSECHostAPIExclusionRefused |
| RO and subtree refusal | TestUnenforcedViewsAndModes |
| stop does not cancel a call | TestStopWaitsForTheRunningCall |
| stage of another view; foreign export (2 runs) | TestBackendResultsAreChecked |
| refusal event | the run hangs in TestSECHostAPIViewAllowlist, waiting for the event |

## Left open

- `sa5`: a `Backend` in the daemon (ServingReady, records, export grant and revoke, root
  `fileid`), starting the server, and its configuration keys. Off by default.
- A client for the node service; only the tests have one.
- Claim provisioning stays a separate admin step.
- Where certificates live, how they are renewed, and the API's port.
- For the task: please annotate `ra5` with this branch and set it to review; I could not run `ask`.
