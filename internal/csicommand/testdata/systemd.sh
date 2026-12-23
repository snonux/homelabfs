#!/bin/sh
# Boots this machine's systemd as PID 1 of private namespaces, for TestSystemd.
# Arguments: an empty directory and the test binary. The root is an overlay whose
# changes are in a tmpfs, so nothing of this machine is changed, and all of it
# ends with the namespaces. The test's output is DIR/out/result.
set -eu
if [ "${3:-}" != inside ]; then
	mkdir "$1/out" "$1/fs"
	# A cgroup of its own, so that the inner systemd cannot see another process.
	cgroup=$(findmnt -n -o TARGET -t cgroup2 | head -n 1)/homelabfs-csi-test
	mkdir -p "$cgroup"
	echo $$ >"$cgroup/cgroup.procs"
	exec unshare --mount --propagation private --pid --fork --kill-child --uts --ipc --net --cgroup "$0" "$1" "$2" inside
fi
fs=$1/fs
root=$fs/root
mount -t tmpfs tmpfs "$fs"
mkdir "$fs/upper" "$fs/work" "$root"
mount -t overlay overlay -o "lowerdir=/,upperdir=$fs/upper,workdir=$fs/work" "$root"
mount -t proc proc "$root/proc"
mount -t sysfs -o ro sysfs "$root/sys"
mount -t cgroup2 cgroup2 "$root/sys/fs/cgroup"
mount --rbind /dev "$root/dev"
mount -t tmpfs tmpfs "$root/run"
mkdir "$root/run/out"
mount --bind "$1/out" "$root/run/out"
cp "$2" "$root/run/test"

# Only these units: the distribution's would pull in the whole system.
units=$root/etc/systemd/system
mount -t tmpfs tmpfs "$units"
cat >"$units/dbus.socket" <<'EOF'
[Unit]
DefaultDependencies=no
[Socket]
ListenStream=/run/dbus/system_bus_socket
EOF
cat >"$units/dbus.service" <<'EOF'
[Unit]
DefaultDependencies=no
Requires=dbus.socket
After=dbus.socket
[Service]
Type=notify
ExecStart=/usr/bin/dbus-daemon --system --address=systemd: --nofork --nopidfile --systemd-activation
EOF
# As in the pod: root without a capability.
cat >"$units/launcher.service" <<'EOF'
[Unit]
DefaultDependencies=no
Requires=dbus.service
After=dbus.service
SuccessAction=exit-force
FailureAction=exit-force
[Service]
Type=oneshot
TimeoutStartSec=100
Environment=HFS_CSI_SYSTEMD=inside
WorkingDirectory=/run
ExecStart=/usr/bin/setpriv --bounding-set=-all --inh-caps=-all --no-new-privs /run/test -test.run=^TestSystemd$ -test.v
StandardOutput=file:/run/out/result
StandardError=inherit
EOF
exec env -i container=hfs-test PATH=/usr/sbin:/usr/bin:/sbin:/bin chroot "$root" \
	/lib/systemd/systemd --system --unit=launcher.service --log-target=console --log-level=notice --show-status=no
