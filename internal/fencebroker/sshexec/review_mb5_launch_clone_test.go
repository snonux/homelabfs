package sshexec

import "testing"

// L1, the side of the host, as it is: a clone that runs under its own name is not seen by the proof about the guest that it was cloned from, although
// its bhyve was started with that guest's permit. So only the guest itself can refuse the launch that is not its own.
func TestReviewACloneIsNotSeenByTheProof(t *testing.T) {
	t.Parallel()
	h, g := fenced(t)
	h.put("processes", " 5000 bhyve -c 2 -m 2G -AHPw -k /var/db/homelabfs-fence/permits/permit-hfs-test0 -U 6b1f0a52-0000-4000-8000-000000000001 hfs-copy\n"+
		" 5001 bhyve: hfs-copy (bhyve)\n")
	h.put("vmm/hfs-copy", "")
	if o, err := h.client.observe(t.Context(), rpc, g); err != nil || !o.positive() {
		t.Errorf("the clone is seen: %+v %v", o, err)
	}
}
