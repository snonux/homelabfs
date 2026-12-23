//go:build linux

package csicommand

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/godbus/dbus/v5"
)

// busSocket is the guest's system bus: the pod mounts the guest's /run/dbus there.
const busSocket = "/run/dbus/system_bus_socket"

// unit is what the launcher asks about a unit. A job that waits or runs has a
// number.
type unit struct {
	name  string
	state string // systemd's ActiveState
	job   uint32
}

// ended: no process of it is watched any more. It can stay loaded for as long as a
// mount command that KillMode=process spared goes on in its cgroup.
func (u unit) ended() bool { return u.job == 0 && (u.state == "inactive" || u.state == "failed") }

// units is systemd's manager.
type units interface {
	list(ctx context.Context, pattern string) ([]unit, error)
	start(ctx context.Context, name string, argv []string) error
	stop(ctx context.Context, name string) error // only asks for it
}

type bus struct{ conn *dbus.Conn }

// busUnit, busProperty and busCommand have the fields of systemd's a(ssssssouso),
// (sv) and (sasb).
type busUnit struct {
	Name, Description, Load, Active, Sub, Following string
	Path                                            dbus.ObjectPath
	Job                                             uint32
	JobType                                         string
	JobPath                                         dbus.ObjectPath
}

type busProperty struct {
	Name  string
	Value dbus.Variant
}

type busCommand struct {
	Path          string
	Argv          []string
	IgnoreFailure bool
}

const busTimeout = 30 * time.Second // for one call, and for the connection

func dialBus(ctx context.Context, socket string) (*bus, error) {
	conn, err := dbus.Dial("unix:path=" + dbus.EscapeBusAddressValue(socket))
	if err != nil {
		return nil, fmt.Errorf("the guest's system bus: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() }) // the handshake has no context
	late := time.AfterFunc(busTimeout, func() { _ = conn.Close() })
	err = conn.Auth([]dbus.Auth{dbus.AuthExternal(strconv.Itoa(os.Geteuid()))})
	if err == nil {
		err = conn.Hello()
	}
	if !stop() || !late.Stop() {
		err = errors.Join(err, errors.New("it took too long, or this process has to end"))
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("the guest's system bus: %w", err), conn.Close())
	}
	return &bus{conn}, nil
}

func (b *bus) Close() error { return b.conn.Close() }

func (b *bus) call(ctx context.Context, method string, args []any, results ...any) error {
	ctx, cancel := context.WithTimeout(ctx, busTimeout)
	defer cancel()
	manager := b.conn.Object("org.freedesktop.systemd1", "/org/freedesktop/systemd1")
	if err := manager.CallWithContext(ctx, "org.freedesktop.systemd1.Manager."+method, 0, args...).Store(results...); err != nil {
		return fmt.Errorf("systemd %s: %w", method, err)
	}
	return nil
}

func (b *bus) list(ctx context.Context, pattern string) (out []unit, err error) {
	var all []busUnit
	err = b.call(ctx, "ListUnitsByPatterns", []any{[]string{}, []string{pattern}}, &all)
	for _, u := range all {
		out = append(out, unit{u.Name, u.Active, u.Job})
	}
	return out, err
}

func (b *bus) stop(ctx context.Context, name string) error {
	var job dbus.ObjectPath
	err := b.call(ctx, "StopUnit", []any{name, "replace"}, &job)
	var e dbus.Error
	if errors.As(err, &e) && e.Name == "org.freedesktop.systemd1.NoSuchUnit" {
		return nil
	}
	return err
}

func (b *bus) start(ctx context.Context, name string, argv []string) error {
	var job dbus.ObjectPath
	none := []struct {
		Name       string
		Properties []busProperty
	}{}
	return b.call(ctx, "StartTransientUnit", []any{name, "fail", unitProperties(argv), none}, &job)
}

// unitProperties is the unit of docs/spec/CSI-deployment.md. It must not have an
// option that gives the unit a mount namespace of its own (ProtectSystem and the
// like): the mounts have to be the guest's.
func unitProperties(argv []string) []busProperty {
	p := func(name string, value any) busProperty { return busProperty{name, dbus.MakeVariant(value)} }
	return []busProperty{
		p("Description", "HomelabFS CSI node service"),
		p("Type", "exec"),
		p("ExecStart", []busCommand{{argv[0], argv, false}}),
		p("KillMode", "process"),
		p("SendSIGKILL", false),
		p("Restart", "no"),
		p("OOMPolicy", "continue"),
		p("TimeoutStopUSec", uint64(60*time.Second/time.Microsecond)),
		p("CollectMode", "inactive-or-failed"),
	}
}
