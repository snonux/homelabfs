package normalnode

// BuildsOneOrder is the plain property of this launch that it builds both memory roles
// over one order (docs/spec/Transactions/06-one-order-joining.md, item 1): what the choice
// of B reads before an install, when there is no authority here and no role yet
// (transition.NodeStatus.OneOrder). It is no word: B gives that per authority, after the
// install. It is true exactly where the roles would build the order, with RoleConfig.runs,
// which no daemon sets; so every launch of a daemon says no.
func (r *Replication) BuildsOneOrder() bool {
	r.mu.Lock()
	s := r.roles
	r.mu.Unlock()
	return s != nil && s.cfg.runs != nil
}
