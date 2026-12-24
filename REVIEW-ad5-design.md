# Review of the design "Takeover in the real daemon" (ad5, 13254b7c)

**WIP. No verdict yet.** Notes from reading the design, the Takeover and Coordination specs and the
code. Still to do: the throwaway tests, the 14 defaults one by one, the exact sentences.

So far no way to two authorities, a stale read or a lost acknowledged write was found in the order of
the steps. What was found, to be checked and worded:

1. The first authority is a file made by hand (`authority-install`). Nothing writes a grant or an
   activation for it, so `D1` ("authority file, etcd's grant and activation agree") cannot hold, and the
   reserved epoch comes from the policy, not from the installed authority.
2. `InstallAuthorityFile` never replaces a file. No slice stores the successor authority on disk.
3. The guard's launch has an incarnation of its own (random or typed); the daemon draws another one at
   its start. The verifier compares it with the authority's. Nobody joins the two.
4. A stop that ends `UNKNOWN` is final in the broker. "Asked again by nonce" then waits for ever.
5. A guest that crashed unobserved has no proof, so "survives a crash of A's guest" is too much.
6. B or C dies after its promise is synced and before its `CLOSED` arrives: the closer takes no answer
   of another launch, so "P holds for the next launch too" is no close.
7. The promise's bytes must be stored before they are sent; with other `Exclusions` at the same
   counters the answer is `CONFLICT`.
8. "O sealed that there is none" needs a check against what others know of O's stream.
9. P7 says to gate at once on a failed read; default 6 waits 10 s. P7, not part 09, is the rule in force.
10. A restarted A without mounts: the lifetime lock and the promises of B and C may be enough.
