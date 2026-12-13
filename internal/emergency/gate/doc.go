// Package gate is the emergency boot gate and the peer-rejecting emergency
// transport Authorizer (EM13; Emergency.md "Independent durable control and
// restart" and "Recovery-only admission of one named peer", Emergency-format
// "Reader, transport, boot and whole-unit migration gates").
//
// Decide is a pure boot decision over evidence the caller loaded before any
// network acceptance: the enrolled identity, the highest durable witness
// (promises), the current kind-4 Control bytes and the broker launch-guard
// state. The designated current launch boots RECOVERING_EMERGENCY, every
// other member boots barred, and missing, unreadable, corrupt, rolled-back
// or conflicting evidence refuses. Nothing is "normal by default".
//
// Authorizer is a transport.Authorizer. In normal mode it delegates to an
// inner normal Authorizer. While the registry Control is active it refuses
// every normal stream kind, admits only the transfer and report kinds of a
// current recovery-only grant that the etcd emergency mirror also lists
// (coord.Policy.CheckRecovery), and Install closes established sessions:
// barred peers are pinned to BarredIncarnation and the one peer a grant
// pairs with is pinned to its granted incarnation, so a later grant lifts a
// bar without a registry install. When the registry and the mirror disagree,
// denial wins (Emergency.md G5).
//
// PRE-zq3: nothing installs this Authorizer or calls Decide on the serving
// path yet, and nothing here runs in the lab.
package gate
