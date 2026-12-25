#!/bin/sh
# try.sh DIR: slice A5's host script `kept` beside a real daemon, on FreeBSD. DIR holds the
# scripts that WriteHostScripts wrote and the daemon. Run as root in a throwaway VM.
S=$1; R=/var/db/homelabfs-smoke/$(date +%s)a; H=$R/v1; C=/var/run/homelabfs-smoke/$(basename "$R"); P=$C.pid
say() { printf '%-58s ' "$1"; shift; out=$("$@" 2>&1); r=$?; echo "exit $r: $(echo "$out" | tr '\n' '|' | cut -c1-150)"; }
mkdir -p /var/db/homelabfs-smoke; chmod 700 /var/db/homelabfs-smoke
A=$(ifconfig vtnet0 | awk '$1=="inet"{print $2; exit}')
uname -sr
echo '{"run":"try"}' > /tmp/mark.$$; M=$(sha256 -q /tmp/mark.$$)
say "host-dir" sh -c "sh $S/host-dir.sh $(basename "$R") v1 $M </tmp/mark.$$" 
[ -d "$H" ] || { ls -la /var/db/homelabfs-smoke; exit 1; }
say "node-init" sh "$S/node-init.sh" "$C" "$P"
N=$(sed -n 's/.*"node_id": *"\([^"]*\)".*/\1/p' "$C/node.json"); U=$(uuidgen)
printf '{"format_version":1,"node_id":"%s","volume_id":"%s","control_dir":"%s","volume_dir":"%s/volume","mountpoint":"%s/mountpoint","nfs_listen":"'"$A"':%s","nfs_client":"10.0.2.2","nfs_logical_bytes":67108864}' "$N" "$U" "$C" "$H" "$H" 20490 > /tmp/conf.$$
F=$(sha256 -q /tmp/conf.$$)
say "config" sh -c "sh $S/config.sh $H $F </tmp/conf.$$"
say "volume-init" sh "$S/volume-init.sh" "$H/config.json"
[ -f "$H/volume/volume.json" ] || exit 1
say "kept before the first start" sh "$S/kept.sh" "$H" "$P" "$M" "$F"
say "serve" sh "$S/serve.sh" "$H/config.json" "$P" "$H/daemon.log"
D=$(cat "$P")
say "kept beside the daemon" sh "$S/kept.sh" "$H" "$P" "$M" "$F"
say "the same, PID file unknown to it" sh "$S/kept.sh" "$H" "$P.none" "$M" "$F"
say "stop with another PID" sh "$S/stop.sh" "$H/config.json" "$P" 1
# the end: kept again and again while the daemon closes; it may say done only afterwards
kill -TERM "$D"; i=0
while [ $i -lt 40 ]; do
	alive=no; kill -0 "$D" 2>/dev/null && alive=yes
	out=$(sh "$S/kept.sh" "$H" "$P" "$M" "$F" 2>&1 | tail -1)
	echo "  closing: before the look alive=$alive: $out"
	case "$out" in *"kept done") break;; esac
	i=$((i + 1))
done
say "kept after the end" sh "$S/kept.sh" "$H" "$P" "$M" "$F"
say "kept twice changes nothing" sh "$S/kept.sh" "$H" "$P" "$M" "$F"
say "wrong mark" sh "$S/kept.sh" "$H" "$P" "$F" "$F"
say "wrong configuration" sh "$S/kept.sh" "$H" "$P" "$M" "$M"
ln -s "$H" "$R/link"; say "a link for the directory" sh "$S/kept.sh" "$R/link" "$P" "$M" "$F"
# the daemon under another name of its configuration: only the volume's lock shows it
cp "$H/config.json" "/tmp/other.$$"
/usr/sbin/daemon -f -p "/tmp/opid.$$" /usr/local/bin/homelabfs nfs-serve --config "/tmp/other.$$" --disposable-validation; sleep 3
echo "  second daemon: $(ps -ww -o command= -p "$(cat "/tmp/opid.$$")")"
say "a daemon with a copy of the configuration" sh "$S/kept.sh" "$H" "$P" "$M" "$F"
kill -TERM "$(cat "/tmp/opid.$$")"; sleep 4
say "after its end" sh "$S/kept.sh" "$H" "$P" "$M" "$F"
say "serve again" sh "$S/serve.sh" "$H/config.json" "$P" "$H/daemon.log"
say "stop" sh "$S/stop.sh" "$H/config.json" "$P" "$(cat "$P")"
say "kept after stop" sh "$S/kept.sh" "$H" "$P" "$M" "$F"
ls "$H"
