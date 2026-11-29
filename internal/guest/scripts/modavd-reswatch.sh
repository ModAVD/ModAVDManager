#!/system/bin/sh
# modavd-reswatch.sh - watches the resource index and manifests of Arknights and, when the game reports that it
# cannot load them, logs what those files hold at that very moment. Read-only. Run as root (adb shell su 0 sh ...).
#
#   daemon         start "watch" and "errwatch" in the background unless they are already running; the first
#                  pass of a watcher started anew logs every file once (the baseline)
#   watch          loop: one pass every TICK seconds
#   errwatch       loop: read the Unity errors from logcat, record the scene on a resource error ("readlog" again
#                  whenever logcat ends)
#   once           one pass
#   readlog        one logcat session of errwatch: ends when logcat ends (tests, by hand)
#   onlog <line>   handle one logcat line as errwatch does
#   onerror <pkg>  record the scene of <pkg> now (the rate limit applies)
#   off            stop all of the above, the logcat readers included
#   status         print the watchers and what is watched per package
#
# Why (ModAVD/ModAVD#89): now and then Arknights fails about 3 s after START on its title page ("[ResourceManager]
# Init failed", DoReloadAllMainAssets in the stack), takes its local resources for invalid and downloads all 14 GB
# again at the next start. Once in dozens of starts here, 3 in 6 for one user; the cause is unknown. The first open
# question is whether the game read wrong bytes (the emulator's storage path: page cache, FUSE, the disk) or right
# bytes it did not accept (the game itself); the second, when the index or the lists were last changed.
#
# A pass stats each file (cheap) and logs a line only when its size or mtime changed, appeared or went: then with
# its md5 and what it was before, so the log shows when each was last written. The md5 is taken only then (a 36 MB
# index takes some tenths of a second). The scene, at the game's error: every file as /data/media, the FUSE view
# and the game's own mount namespace see it (size, mtime, md5), each compared with the last pass and the views with
# each other; on any difference the page cache is dropped and the md5 taken again from /data/media (gone then: the
# cached pages were bad; still there: it is on the disk). Then the memory state and the end of the kernel log.
#
# The files, below /data/media/0/Android/data/<package>/files/ of each package on LIST that is installed:
# Bundles/*.idx (every one there), Bundles/hot_update_list.json, Bundles/persistent_res_list.json. Nothing is
# written there or into the game's other folders; the state of the passes is kept in BASE. The download disk of
# modavd-dldisk.sh sits on HGGameUpdate/HGDownload of the FUSE view and has nothing to do with these files.
#
# Each logcat line goes through log -t $TAG, at most MAXLINE bytes. The scene starts with
# "<package> Init failed scene begin" and ends with "<package> Init failed scene end (took N ms)", whichever of the
# two messages set it off, at most once per package in GAP seconds.

R=${MODAVD_RESWATCH_ROOT:-}
TAG=modavd-reswatch
BASE=$R/data/local/tmp/$TAG
MEDIA=$R/data/media/0/Android/data
FUSE=$R/mnt/user/0/emulated/0/Android/data
# both packages keep the same set of resource files
LIST="com.hypergryph.arknights com.hypergryph.arknights.bilibili"
FIXED="Bundles/hot_update_list.json Bundles/persistent_res_list.json"
TICK=3
GAP=10
MAXLINE=1000
# -T 1: start at the end of the buffer instead of reading the whole of it again (the one line it repeats, and the
# line repeated after a restart, are recognised by .lastline); -s Unity:E: Unity's errors only
LOGCAT_ARGS="-v threadtime -T 1 -s Unity:E"

say() {
    _m="$*"
    [ ${#_m} -gt $MAXLINE ] && _m=$(printf '%s' "$_m" | cut -c 1-$MAXLINE)
    echo "$TAG: $_m"
    /system/bin/log -t $TAG "$_m" 2>/dev/null
}

installed() { [ -d "$R/data/data/$1" ]; }
uid_of() { stat -c %u "$R/data/data/$1" 2>/dev/null; }
cmd_of() { { tr '\0' '\n' < "$R/proc/$1/cmdline"; } 2>/dev/null | head -n 1; }
stat_of() { stat -c '%s %Y' "$1" 2>/dev/null; }
md5_of() {
    _s=$(md5sum "$1" 2>/dev/null)
    if [ -n "$_s" ]; then echo "${_s%% *}"; else echo unreadable; fi
}

# uptime in s and in 1/100 s (monotonic: the rate limit and the time a scene took)
uptime_s() { _u=$(cut -d' ' -f1 "$R/proc/uptime" 2>/dev/null); echo "${_u%.*}" | sed 's/^0*\([0-9]\)/\1/'; }
uptime_cs() {
    _u=$(cut -d' ' -f1 "$R/proc/uptime" 2>/dev/null)
    case "$_u" in *.*) echo "${_u%.*}${_u#*.}" | sed 's/^0*\([0-9]\)/\1/' ;; *) echo 0 ;; esac
}

# main_pid <package>: the game's main process (its uid, command line exactly the package name); nothing if none
main_pid() {
    _u=$(uid_of "$1")
    [ -n "$_u" ] || return 0
    for _p in $(pgrep -u "$_u" 2>/dev/null); do
        [ "$(cmd_of "$_p")" = "$1" ] && { echo "$_p"; return 0; }
    done
}

# names_of <package>: the watched files, relative to files/: those there now, the fixed ones, those of the last pass
names_of() {
    {
        for _f in "$MEDIA/$1/files"/Bundles/*.idx; do [ -e "$_f" ] && echo "${_f#"$MEDIA/$1/files/"}"; done
        for _f in $FIXED; do echo "$_f"; done
        [ -f "$BASE/$1.state" ] && awk '{ print $1 }' "$BASE/$1.state"
    } | sort -u
}

# state_get <package> <name>: "size mtime md5 at" of the last pass ("MISSING - - at"), nothing if not seen
state_get() { awk -v n="$2" '$1 == n { print $2, $3, $4, $5; exit }' "$BASE/$1.state" 2>/dev/null; }

# scan <package>: one pass. State file lines: <name> <size> <mtime> <md5> <date +%s when the md5 was taken>
scan() {
    pkg=$1
    st=$BASE/$pkg.state
    if ! installed "$pkg"; then
        if [ -f "$st" ]; then rm -f "$st"; say "$pkg: not installed any more"; fi
        return 0
    fi
    mkdir -p "$BASE" || return 0
    first=
    [ -f "$st" ] || first=1
    now=$(date +%s)
    : > "$st.new" || return 0
    for n in $(names_of "$pkg"); do
        f=$MEDIA/$pkg/files/$n
        old=$(state_get "$pkg" "$n")
        cur=$(stat_of "$f")
        set -f; set -- $old; set +f
        os=$1; om=$2; o5=$3
        if [ -z "$cur" ]; then
            if [ "$os" = MISSING ]; then echo "$n $old" >> "$st.new"; continue; fi
            echo "$n MISSING - - $now" >> "$st.new"
            if [ -z "$old" ]; then
                say "$pkg: baseline $n MISSING"
            else
                say "$pkg: changed $n MISSING (was size=$os mtime=$om md5=$o5)"
            fi
            continue
        fi
        if [ -n "$old" ] && [ "$os $om" = "$cur" ]; then echo "$n $old" >> "$st.new"; continue; fi
        sum=$(md5_of "$f")
        echo "$n $cur $sum $now" >> "$st.new"
        set -f; set -- $cur; set +f
        if [ -n "$first" ]; then
            say "$pkg: baseline $n size=$1 mtime=$2 md5=$sum"
        elif [ -z "$old" ] || [ "$os" = MISSING ]; then
            say "$pkg: changed $n size=$1 mtime=$2 md5=$sum (was MISSING)"
        else
            say "$pkg: changed $n size=$1 mtime=$2 md5=$sum (was size=$os mtime=$om md5=$o5)"
        fi
    done
    mv -f "$st.new" "$st"
}

pass() { for _q in $LIST; do scan "$_q"; done; }

# scene <package> <what set it off>
scene() {
    pkg=$1
    why=$2
    mkdir -p "$BASE"
    t=$(uptime_s)
    last=$(cat "$BASE/.$pkg.scene" 2>/dev/null)
    if [ -n "$last" ] && [ -n "$t" ] && [ "$t" -ge "$last" ] && [ $((t - last)) -lt $GAP ]; then
        say "$pkg: resource error again within $GAP s of the last scene, not recorded"
        return 0
    fi
    echo "$t" > "$BASE/.$pkg.scene"
    date '+%m-%d %H:%M:%S' > "$BASE/.$pkg.scenetime"
    t0=$(uptime_cs)
    gp=$(main_pid "$pkg")
    say "$pkg Init failed scene begin gamepid=${gp:-none} trigger: $why"
    # media always (its folder gone is part of the scene); the other views only where they can be seen at all
    views="media=$MEDIA/$pkg/files"
    for _v in "fuse=$FUSE/$pkg/files" ${gp:+"game=$R/proc/$gp/root/storage/emulated/0/Android/data/$pkg/files"}; do
        if [ -d "${_v#*=}" ]; then views="$views $_v"; else say "$pkg scene: no ${_v%%=*} view, ${_v#*="$R"} not there"; fi
    done
    bad=
    msums=
    names=$(names_of "$pkg")
    for n in $names; do
        old=$(state_get "$pkg" "$n")
        set -f; set -- $old; set +f
        os=$1; om=$2; o5=$3; oat=$4
        sums=
        for _v in $views; do
            vn=${_v%%=*}
            f=${_v#*=}/$n
            if [ -e "$f" ]; then
                sum=$(md5_of "$f")
                set -f; set -- $(stat_of "$f"); set +f
                cs=${1:-?}; cm=${2:-?}
            else
                sum=MISSING; cs=MISSING; cm=-
            fi
            if [ "$sum" = unreadable ]; then
                cmp=unreadable
            elif [ -z "$old" ]; then
                cmp="not seen by a pass"
            elif [ "$sum" = "$o5" ] || { [ "$os" = MISSING ] && [ "$sum" = MISSING ]; }; then
                cmp=same
            else
                bad=1
                cmp=DIFFERENT
                [ "$cs $cm" = "$os $om" ] && cmp="DIFFERENT with the same size and mtime"
                cmp="$cmp (last pass size=$os mtime=$om md5=$o5 at $oat)"
            fi
            say "$pkg scene $vn $n size=$cs mtime=$cm md5=$sum, last pass: $cmp"
            [ "$sum" = unreadable ] || sums="$sums $vn=$sum"
            [ "$vn" = media ] && msums="$msums $n=$sum"
        done
        set -f; set -- $sums; set +f
        one=${1#*=}
        differ=
        for _x in "$@"; do [ "${_x#*=}" = "$one" ] || differ=1; done
        if [ -n "$differ" ]; then bad=1; say "$pkg scene $n views DIFFER:$sums"; fi
    done
    if [ -z "$bad" ]; then
        say "$pkg scene: same in every view and as at the last pass, page cache not dropped"
    elif { echo 1 > "$R/proc/sys/vm/drop_caches"; } 2>/dev/null; then
        say "$pkg scene: dropped the page cache, md5 from /data/media again:"
        for n in $names; do
            f=$MEDIA/$pkg/files/$n
            before=?
            for _x in $msums; do case "$_x" in "$n="*) before=${_x#*=} ;; esac; done
            if [ -e "$f" ]; then sum=$(md5_of "$f"); else sum=MISSING; fi
            say "$pkg scene after drop_caches $n md5=$sum (before $before)"
        done
    else
        say "$pkg scene: cannot drop the page cache"
    fi
    say "$pkg scene meminfo: $(grep -E '^(MemTotal|MemFree|MemAvailable|Cached|SwapFree):' "$R/proc/meminfo" 2>/dev/null |
        tr -s ' ' | tr '\n' ' ')"
    [ -r "$R/proc/pressure/memory" ] && say "$pkg scene pressure/memory: $(tr '\n' ' ' < "$R/proc/pressure/memory")"
    kl=$(dmesg 2>/dev/null | tail -n 40)
    [ -n "$kl" ] || kl=$(logcat -b kernel -d -t 40 2>/dev/null)
    printf '%s\n' "$kl" | while IFS= read -r _l; do [ -n "$_l" ] && say "$pkg scene kernel: $_l"; done
    t1=$(uptime_cs)
    say "$pkg Init failed scene end (took $(( (t1 - t0) * 10 )) ms)"
}

# onlog <logcat line>: the scene of the package whose process logged it; when that process cannot be told any more,
# of every listed package that is installed. A process of another app saying the same is not ours.
onlog() {
    line=$1
    case "$line" in
    *"[ResourceManager] Init failed"* | *"Failed to deserialize manifest"*) ;;
    *) return 0 ;;
    esac
    mkdir -p "$BASE"
    [ "$(cat "$BASE/.lastline" 2>/dev/null)" = "$line" ] && return 0
    printf '%s\n' "$line" > "$BASE/.lastline"
    # threadtime: MM-DD hh:mm:ss.mmm PID TID level tag: message
    set -f; set -- $line; set +f
    lp=$3
    case "$lp" in '' | *[!0-9]*) lp= ;; esac
    c=
    [ -n "$lp" ] && c=$(cmd_of "$lp")
    if [ -n "$c" ]; then
        c=${c%%:*}
        for _q in $LIST; do [ "$_q" = "$c" ] && scene "$_q" "$line"; done
        return 0
    fi
    for _q in $LIST; do installed "$_q" && scene "$_q" "$line (process ${lp:-?} gone)"; done
}

readlog() {
    logcat $LOGCAT_ARGS 2>/dev/null | while IFS= read -r _l; do onlog "$_l"; done
}

watchers() { pgrep -f "$TAG.sh watch"; }
errwatchers() { pgrep -f "$TAG.sh errwatch"; }
readers() { pgrep -f "logcat $LOGCAT_ARGS"; }

case "$1" in
daemon)
    mkdir -p "$BASE"
    if [ -z "$(watchers)" ]; then
        # started anew (a boot, or after off): its first pass is the baseline
        rm -f "$BASE"/*.state "$BASE"/*.state.new
        nohup setsid sh "$0" watch > /dev/null 2>&1 &
    fi
    if [ -z "$(errwatchers)" ]; then
        # a logcat left behind by a reader that was stopped alone
        for p in $(readers); do kill "$p" 2>/dev/null; done
        nohup setsid sh "$0" errwatch > /dev/null 2>&1 &
    fi
    i=0
    while [ $i -lt 10 ] && { [ -z "$(watchers)" ] || [ -z "$(errwatchers)" ]; }; do sleep 0.1; i=$((i + 1)); done
    ;;
watch)
    for p in $(watchers); do
        [ "$p" -lt $$ ] && exit 0
    done
    while true; do
        pass
        sleep $TICK
    done
    ;;
errwatch)
    for p in $(errwatchers); do
        [ "$p" -lt $$ ] && exit 0
    done
    while true; do
        readlog
        sleep $TICK
    done
    ;;
once)
    pass
    ;;
readlog)
    readlog
    ;;
onlog)
    onlog "$2"
    ;;
onerror)
    case " $LIST " in *" $2 "*) ;; *) echo "usage: $0 onerror <package of: $LIST>"; exit 2 ;; esac
    scene "$2" "by hand"
    ;;
off)
    # the loops first, so that none starts a new logcat, then the logcat readers (a reader's logcat outlives it)
    for p in $(watchers) $(errwatchers); do [ "$p" != "$$" ] && kill "$p" 2>/dev/null; done
    for p in $(readers); do kill "$p" 2>/dev/null; done
    say "stopped"
    ;;
status)
    echo "watchers: $(watchers | tr '\n' ' ')"
    echo "errwatch: $(errwatchers | tr '\n' ' ')"
    for p in $LIST; do
        if ! installed "$p"; then echo "$p: not installed"; continue; fi
        st=$BASE/$p.state
        if [ ! -f "$st" ]; then echo "$p: not scanned yet"; continue; fi
        s="watching $(grep -c . "$st") files, $(grep -c ' MISSING ' "$st") missing"
        [ -f "$BASE/.$p.scenetime" ] && s="$s; last scene at $(cat "$BASE/.$p.scenetime")"
        echo "$p: $s"
    done
    ;;
*)
    echo "usage: $0 daemon|watch|errwatch|once|readlog|onlog <line>|onerror <package>|off|status"
    exit 2
    ;;
esac
