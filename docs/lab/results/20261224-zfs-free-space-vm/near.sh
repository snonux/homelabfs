#!/bin/sh
# near.sh: lateness of ZFS's free space near the end, by bands of what is really left. Quota on a dataset, a full small pool, and far from any end.
T=$(mktemp -d /root/near.XXXXXX); echo "kept $T"
case1() { # NAME DIR KIB-PER-APPEND WRITERS LIMIT-KIB
 name=$1; M=$2; b=$3; w=$4; lim=$5; k=1; s=$(df -k $M | awk 'NR==2{print $4}'); : >$T/$name
 while [ $k -le $w ]; do ( n=0; while [ $n -lt $lim ] && dd if=/dev/random of=$M/j$k bs=${b}k count=1 oseek=$((n/b)) conv=notrunc,fsync 2>/dev/null; do n=$((n+b)); echo $n >$T/n.$name.$k; if [ $k = 1 ]; then a=$(df -k $M | awk 'NR==2{print $4}'); t=0; for f in $T/n.$name.*; do read x <$f; t=$((t+x)); done; echo "$t $a" >>$T/$name; fi; done ) & k=$((k+1)); done; wait
 awk -v s=$s -v name=$name '{left=s-$1; late=$2-left; b=left<4096?"0-4":left<8192?"4-8":left<16384?"8-16":left<65536?"16-64":">64"; if(late>m[b])m[b]=late; c[b]++} END{printf "%s start %d KiB:",name,s; split("0-4 4-8 8-16 16-64 >64",o," "); for(i=1;i<=5;i++) if(c[o[i]]) printf "  left %s MiB: late max %d KiB (%d looks)",o[i],m[o[i]],c[o[i]]; print ""}' $T/$name; }
ds() { zfs create -o quota=$2 -o compression=off -o mountpoint=$T/$1 hfsdata0/near$$-$1; }
for x in 130 32; do ds q$x 24M; case1 quota24M-append$x $T/q$x $x 1 30000; done
ds two 24M; case1 quota24M-two-writers $T/two 32 2 30000
ds far 6G; case1 far-from-the-end $T/far 130 1 60000
truncate -s 160M $T/vdev; zpool create -m $T/pool -O compression=off near$$ $T/vdev; case1 small-pool $T/pool 130 1 200000
zpool list -H -o name,size,alloc,free near$$
ds q4 12M; case1 quota12M-append4 $T/q4 4 1 30000; echo END
