package powercycle

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

// Several volumes on the same three guests. Each has three daemons, clients and roles of its own. Coordination and guests are for all of them.

// Part is what a run knows of one volume.
type Part struct {
	// Cut is there once the drain was complete. Unclean says why the stop is no clean one all the same.
	Cut     *Cut     `json:"cut,omitempty"`
	Unclean []string `json:"unclean,omitempty"`
	// Left says that the first daemon of the volume has ended: behind that there is no way back to its drain.
	Left bool `json:"left,omitempty"`
	// Before is the attempt that the leader knew at the beginning, and Attempt the one of this run.
	Before  string `json:"before,omitempty"`
	Attempt string `json:"attempt,omitempty"`
}

func (m Manifest) volumes() []string { return append([]string{m.Volume}, m.Also...) }

// views are the manifests of each volume alone.
func (m Manifest) views() (out []Manifest) {
	for _, id := range m.volumes() {
		v := m
		v.Volume, v.Also, v.Targets = id, nil, nil
		for _, t := range m.Targets {
			if len(m.Also) == 0 || t.Volume == id || t.Kind != Daemon && t.Kind != Client {
				v.Targets = append(v.Targets, t)
			}
		}
		out = append(out, v)
	}
	idle := true
	for _, v := range out {
		idle = idle && v.roleOf(m.Maintain) == Third
	}
	for i := range out {
		out[i].idle = idle
	}
	return out
}

// checkVolumes holds that each daemon and client is of one of the volumes. All are powered off together only if they have the same roles on the same nodes: the start
// has the guest of each sequencer stopped, and that would end a daemon that another volume needs.
func (m Manifest) checkVolumes() (errs []error) {
	all, names := m.volumes(), map[string]bool{}
	for i, id := range m.Also {
		if err := isUUID(id); err != nil || slices.Contains(all[:i+1], id) {
			errs = append(errs, fmt.Errorf("also: %q is no UUID, or is there twice", id))
		}
	}
	for _, t := range m.Targets {
		if names[t.Name] {
			errs = append(errs, fmt.Errorf("two targets have the name %q", t.Name))
		}
		names[t.Name] = true
		switch own := t.Kind == Daemon || t.Kind == Client; {
		case own && len(m.Also) != 0 && !slices.Contains(all, t.Volume):
			errs = append(errs, fmt.Errorf("target %q: volume %q is none of this manifest", t.Name, t.Volume))
		case (!own || len(m.Also) == 0) && t.Volume != "":
			errs = append(errs, fmt.Errorf("target %q: only a daemon and a client have a volume, and only if the manifest has more than one", t.Name))
		}
	}
	if m.Maintain != "" {
		return errs
	}
	views := m.views()
	for _, v := range views[1:] {
		for _, t := range v.of(Daemon) {
			if role := views[0].roleOf(t.Node); role != t.Role {
				errs = append(errs, fmt.Errorf("target %q is the %s, and its node has the %s of another volume: volumes with other roles are not powered off together", t.Name, t.Role, role))
			}
		}
	}
	return errs
}

// each does a part of a phase for one volume behind the other, with what the run knows of that one.
func (r *Runner) each(do func(*Runner, context.Context) error) func(context.Context) error {
	return func(ctx context.Context) error {
		for _, m := range r.Manifest.views() {
			v := *r
			v.Manifest, v.Part = m, r.Parts[m.Volume]
			err := do(&v, ctx)
			if r.changed = v.changed; err != nil {
				if len(r.Manifest.Also) != 0 {
					err = fmt.Errorf("%w (volume %s)", err, m.Volume)
				}
				return err
			}
			if err := ctx.Err(); err != nil {
				return errors.Join(ErrWaiting, err)
			}
		}
		return nil
	}
}
