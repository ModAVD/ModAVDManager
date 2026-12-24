#!/system/bin/sh
# modavd-dldisk.sh - a checkpoint disk under the download folder of games that
# fsync after every few KB. Run as root (adb shell su 0 sh ...).
#
#   daemon  one pass now (waits up to 20 s for the shared storage), then start
#           "watch" in the background unless it is already running
#   watch   loop: one pass every TICK seconds
#   once    one pass
#   release pause the watcher and unmount the disks for shutdown, keeping their images
#   off     stop the watcher; copy what the disks hold back into the plain
#           folders, unmount and delete them (the disk of a running game stays
#           until the next boot; so does one that cannot be read, or whose
#           copy would overwrite a newer download in the plain folder)
#   status  print current state
#
# Why: Arknights writes its resource packages 7 KB at a time and calls fsync
# after each piece. On /data every fsync is three write requests in a row, each
# a round trip to the host: about 8 MiB/s (ModAVD/ModAVD#35), 11 with the
# shorter round trip of modavd's QEMU arguments. With the folder on this disk:
# 73-95 MiB/s (11-10, as fast as the network and the unpacking allow).
#
# The disk: an ext4 image on /data, mounted through a loop device with
# data=journal and a commit every 3 s, and over it an overlayfs in "volatile"
# mode, mounted on the game's folder as apps see it. In that mode fsync
# returns at once and nothing is passed down; the ext4 below commits by
# itself every 3 s, and that commit does flush the image file into /data.
# So an fsync'ed byte reaches the host up to 3 s later than on /data. After
# a hard kill the journal is replayed and the whole folder is what it was at
# the last commit: file sizes, renames and the game's own index files all
# from the same moment, and the game resumes its downloads by file size as
# it always does. 11-10: three hard kills in the middle of a download, the
# game carried on each time and finished all 15 GB without an unpack error.
# A plain "do not wait for fsync" on /data cannot give that: there a file's
# size can be committed before its data (ModAVD/ModAVD#96, error 302).
#
# discard hands the blocks of deleted packages back to /data: without it the
# image grew to 13.5 GB for 8 MB of files and filled a 32 GB data disk.
#
# The disk of a game lives in $BASE/<short name>/, not <package name>: the toybox losetup of the guest refuses an
# image path of more than 63 bytes, and the one of com.hypergryph.arknights.bilibili was 70 (ModAVD/ModAVD#473).
#
# What a pass does for each entry of LIST (package:folder below the package's
# Android/data directory:short name of the disk's directory), never while a process of the package is running:
#   - package not installed: remove its disk, if any;
#   - folder missing (never started, or app data cleared): what an old image
#     holds belongs to an earlier life of the app, so it goes; the folder is
#     made the way the system makes it for the app (owner, ext_data_rw, 2770);
#   - partial download in the plain folder: seed the disk with the whole
#     tree once. Keep the original as a fallback, not as a second writer;
#   - otherwise: make the image if missing, mount both layers.
# Failing to make or mount the disk of a game three times (this boot) ends the tries for that game until the next boot:
# otherwise a failure that stays would make a 16 GB image and run mke2fs every TICK for ever. The game then downloads
# into its plain folder, status says why, and a success clears the count (ModAVD/ModAVD#473).
# The watcher repeats this, so a game installed after boot gets its disk
# before its first start, and a mount lost with the shared storage (framework
# restart) comes back. A disk found under the package name (before the short names) is moved to its new directory
# first, with the download that was in it.

R=${MODAVD_DLDISK_ROOT:-}
TAG=modavd-dldisk
BASE=$R/data/local/tmp/$TAG
MEDIA=$R/data/media/0/Android/data
VIEW=$R/mnt/user/0/emulated/0/Android/data
MI=$R/proc/self/mountinfo
HOLD=$BASE/.release-$(cat "$R/proc/sys/kernel/random/boot_id" 2>/dev/null)
# Endfield uses the same downloader: same folder, same 8 KB writes (11-15: 15700 write calls for 124 MB in 10 s,
# 5.5 times that written to the data disk). Its packages are up to 1.6 GB each, two at a time.
LIST="com.hypergryph.arknights:files/HGGameUpdate/HGDownload:ak com.hypergryph.arknights.bilibili:files/HGGameUpdate/HGDownload:akb com.hypergryph.endfield:files/HGGameUpdate/HGDownload:ef"
SIZE=16G
MIN_FREE_KB=2097152
TICK=3
MAX_FAILS=3
OLD_DISK_BUSY="the old disk is still busy, downloads stay in the plain folder"

# In a subshell: a shell may keep a message that it could not write (nobody reads any more, see the trap below) and put
# it into the output of the next $(...).
say() { (echo "$TAG: $*"); /system/bin/log -t $TAG "$*" 2>/dev/null; }

# note <package> <text>: say it when it changes; status prints the latest
note() {
    f=$BASE/.$1.note
    [ "$(cat "$f" 2>/dev/null)" = "$2" ] && return 0
    mkdir -p "$BASE" && echo "$2" > "$f"
    say "$1: $2"
}

# count_fail <package> <what failed>: one more failure of the disk of this game this boot; the third ends the tries
count_fail() {
    f=$BASE/.$1.fails
    n=$(cat "$f" 2>/dev/null)
    n=$(( ${n:-0} + 1 ))
    mkdir -p "$BASE" && echo "$n" > "$f"
    [ "$n" -ge $MAX_FAILS ] && note "$1" "the disk failed $MAX_FAILS times, no more tries until the next boot (last: $2)"
    return 0
}
gave_up() { [ "$(cat "$BASE/.$1.fails" 2>/dev/null || echo 0)" -ge $MAX_FAILS ]; }

mounted() { grep -q " ${1#$R} " "$MI" 2>/dev/null; }
read_only() { grep " ${1#$R} " "$MI" 2>/dev/null | grep -q " ro[, ]"; }
uid_of() { stat -c %u "$R/data/data/$1" 2>/dev/null; }
running() { [ -n "$(pgrep -u "$1" 2>/dev/null | head -1)" ]; }
# Match the entire backing path: dl.img.bak is not our loop.
loop_of() {
    losetup -a 2>/dev/null | awk -v img="${1#$R}" '
        $NF == "(" img ")" || $NF == img { sub(/:$/, "", $1); print $1; exit }'
}
label_of() { ls -Zd "$1" 2>/dev/null | cut -d' ' -f1; }
# a message of a failed command on one line
flat() { printf '%s' "$1" | tr '\n\r' '  '; }

# The overlay's lowerdir is EMPTY and inside the image. /data/media is
# hidden by the mount, not a layer that overlayfs can copy up from. Seed
# the whole upper (including index.json) before exposing it to the game.
# Keep a cheap fingerprint of the original in the disk's private directory:
# after release or a lost mount, never replay the old partial over the new
# one, nor overwrite a separate download made without the disk. Compare
# inode, size and both high-resolution timestamps, not the order of readdir
# or just the size (the game can overwrite its index in place).
snapshot() {
    # Reject non-regular entries and ambiguous line boundaries. A failed
    # walk/stat is not evidence that the plain folder stayed the same.
    find "$1" \( ! -type d ! -type f -o -name '*
*' \) -print > "$d/.invalid" &&
        [ ! -s "$d/.invalid" ] &&
        find "$1" -type f -print > "$d/.names" &&
        TZ=UTC0 LC_ALL=C find "$1" -type f -exec stat -c '%i %s %y %z %n' {} + > "$d/.raw" &&
        [ "$(wc -l < "$d/.raw")" = "$(wc -l < "$d/.names")" ] &&
        LC_ALL=C sort "$d/.raw" > "$2"
}

plain_unchanged() {
    snapshot "$lower" "$d/.now" && cmp -s "$d/.now" "$d/adopted"
}

# The index alone is normal even without a download.
download_list() {
    find "$1" ! -type d ! -path "$1/index.json" -print > "$d/.files"
}

can_return() {
    if [ -f "$d/adopted" ]; then
        plain_unchanged
    else
        download_list "$lower" && [ ! -s "$d/.files" ]
    fi
}

prepare_upper() {
    # .incoming is a copy that was never published, so the game has never
    # seen it. Without a baseline, or with a plain folder that has moved on
    # since, start over from the plain folder (.prior held only an index).
    if [ ! -f "$d/adopted" ] || { [ -d "$in/.incoming" ] && ! plain_unchanged; }; then
        rm -rf "$in/.incoming" "$in/.prior" && rm -f "$d/adopted" || return 1
    fi
    if [ ! -f "$d/adopted" ]; then
        mkdir -p "$in/upper" && download_list "$lower" || return 1
        [ -s "$d/.files" ] || return 0
        # A pre-existing download with no baseline could be newer. An
        # index-only upper from an earlier boot, however, is fine.
        download_list "$in/upper" && [ ! -s "$d/.files" ] || return 1
        need=$(du -sk "$lower") || return 1
        free=$(df -k "$R/data" 2>/dev/null | awk 'NR == 2 { print $4 }')
        need=${need%%[!0-9]*}
        [ -n "$need" ] && [ "${free:-0}" -ge "$(( MIN_FREE_KB + need ))" ] || return 1
        if ! { snapshot "$lower" "$d/.before" && [ -s "$d/.before" ] &&
            cp -a "$lower" "$in/.incoming" &&
            chcon -R "$c" "$in/.incoming" &&
            sync && ! running "$uid" &&
            snapshot "$lower" "$d/.now" && cmp -s "$d/.now" "$d/.before" &&
            mv "$d/.before" "$d/adopted"; }; then
            rm -rf "$in/.incoming"
            return 1
        fi
    else
        plain_unchanged || return 1
    fi
    # A stop between renames leaves a complete, unpublished copy.
    if [ -d "$in/.incoming" ]; then
        if [ -d "$in/upper" ]; then
            [ ! -e "$in/.prior" ] && mv "$in/upper" "$in/.prior" || return 1
        fi
        mv "$in/.incoming" "$in/upper" && sync || return 1
    fi
    [ -d "$in/upper" ]
}

unmount_for_return() {
    v=$(cat "$d/view" 2>/dev/null)
    if running "$uid" || { [ -n "$v" ] && mounted "$v" && ! umount "$v"; }; then
        RETURN_ERR="disk in use, kept"
        return 1
    fi
}

# From here on the disk only waits to be deleted. If that fails (inner still
# busy), the next off or pass must not compare the returned files with the old
# baseline and take them for another download, nor copy them a second time.
handed_back() { echo 1 > "$d/returned" && sync; }

# Return an adopted tree as a whole: a file removed/renamed on the disk
# must not reappear from the plain snapshot. Stage beside the destination
# so the final moves are renames, not copies across filesystems.
return_download() {
    RETURN_ERR="could not copy the downloads back, disk kept"
    if [ ! -f "$d/adopted" ]; then
        unmount_for_return && cp -a "$d/inner/upper/." "$lower/" && sync && handed_back
        return
    fi
    # Leave the disk visible throughout the long copy. If the game starts
    # (even if it exits again) do not publish a stale copy or detach under it.
    stage=$(mktemp -d "${lower%/*}/.modavd.XXXXXXXX") || return 1
    # Recorded before the copy: whatever stops it, the next pass or off knows what to delete.
    if ! { echo "$stage" > "$d/returning" && snapshot "$d/inner/upper" "$d/.active" &&
        cp -a "$d/inner/upper" "$stage/new" &&
        chcon -R "$(label_of "$lower")" "$stage/new" &&
        sync && plain_unchanged &&
        snapshot "$d/inner/upper" "$d/.now" && cmp -s "$d/.now" "$d/.active" &&
        unmount_for_return && mv "$lower" "$stage/old"; }; then
        rm -rf "$stage" && rm -f "$d/returning"
        return 1
    fi
    if [ -e "$lower" ] || ! mv "$stage/new" "$lower"; then
        [ ! -e "$lower" ] && mv "$stage/old" "$lower" && rm -rf "$stage" && rm -f "$d/returning"
        return 1
    fi
    handed_back && rm -rf "$stage" && rm -f "$d/returning"
}

# Interrupted during the copy: the plain folder is untouched, only the staged
# copy has to go. Interrupted between the two renames: restore the original
# before either setup or off can mistake the missing folder for cleared
# application data. Interrupted after the second one: the new tree is in place,
# only the marker is missing.
recover_plain() {
    [ -f "$d/returning" ] || return 0
    stage=$(cat "$d/returning") || return 1
    ours=
    if [ "${stage%/*}" = "${lower%/*}" ] && [ ! -L "$stage" ] && [ ! -L "$stage/old" ]; then
        case "${stage##*/}" in .modavd.????????) ours=1 ;; esac
    fi
    if [ ! -d "$lower" ]; then
        [ -n "$ours" ] && [ -d "$stage/old" ] && mv "$stage/old" "$lower" || return 1
    elif [ -n "$ours" ] && [ -d "$stage/old" ]; then
        if [ -e "$stage/new" ]; then
            ours= # the app made a folder of its own in between: delete neither tree
        else
            handed_back || return 1
        fi
    fi
    # The cp of a killed off can still be writing: keep the record until the copy is really gone.
    [ -z "$ours" ] || rm -rf "$stage" || return 1
    rm -f "$d/returning"
}

# mkpath <package> <folder> <uid>
mkpath() {
    c=$(label_of "$MEDIA")
    [ -n "$c" ] || return 1
    p=$MEDIA
    for seg in $1 $(echo "$2" | tr / ' '); do
        p=$p/$seg
        [ -d "$p" ] && continue
        mkdir "$p" && chown "$3:1078" "$p" && chmod 2770 "$p" && chcon "$c" "$p" || return 1
    done
}

# drop <directory name>: unmount and delete a disk; fails while something still uses it
drop() {
    dd=$BASE/$1
    [ -d "$dd" ] || return 0
    v=$(cat "$dd/view" 2>/dev/null)
    if [ -n "$v" ] && mounted "$v"; then umount "$v" || return 1; fi
    if mounted "$dd/inner"; then umount "$dd/inner" || return 1; fi
    l=$(loop_of "$dd/dl.img")
    [ -n "$l" ] && losetup -d "$l" 2>/dev/null
    # in this order: a stop halfway must not leave a baseline without its image, nor an image without "returned"
    rm -f "$dd/dl.img" "$dd/adopted" && rm -rf "$dd"
}

# open_image <directory name>: the image mounted on its inner directory (journal replay included); what the failed
# command said is left in OPEN_ERR
open_image() {
    dd=$BASE/$1
    OPEN_ERR=
    mounted "$dd/inner" && return 0
    l=$(loop_of "$dd/dl.img")
    if [ -z "$l" ]; then
        l=$(losetup -f -s "$dd/dl.img" 2>&1) || { OPEN_ERR=$(flat "$l"); return 1; }
    fi
    if ! err=$(mount -t ext4 -o noatime,data=journal,commit=3,discard "$l" "$dd/inner" 2>&1); then
        OPEN_ERR=$(flat "$err")
        return 1
    fi
}

# migrate <package> <directory name>: a disk made under the package name moves to its short directory, the download
# in it with it. Fails while the old disk cannot be let go (still under the game's folder, or its image does not
# unmount): the caller then leaves this game alone for the pass, so no second disk is made beside the old one.
migrate() {
    old=$BASE/$1; new=$BASE/$2
    [ -d "$old" ] || return 0
    v=$(cat "$old/view" 2>/dev/null)
    if [ -n "$v" ] && mounted "$v"; then return 1; fi
    if mounted "$old/inner"; then umount "$old/inner" || return 1; fi
    if [ -d "$new" ]; then
        # the new one rules
        drop "$1" && say "$1: the old disk directory is removed"
        return 0
    fi
    l=$(loop_of "$old/dl.img")
    [ -n "$l" ] && losetup -d "$l" 2>/dev/null
    if ! mv "$old" "$new"; then say "$1: cannot move the disk to ${new#$R}"; return 1; fi
    say "$1: the disk moved to ${new#$R}"
    return 0
}

# Keep checking at the same interval for new installs. With no games or
# leftovers, shell tests alone avoid spawning helpers and writing .lock.
# Uninstall can leave either disk name, or just a failed attempt.
needs_setup() {
    [ -d "$R/data/data/$1" ] || [ -d "$BASE/$2" ] || [ -d "$BASE/$1" ] ||
        [ -e "$BASE/.$1.note" ] || [ -e "$BASE/.$1.fails" ]
}

needs_pass() {
    for entry in $LIST; do
        needs_setup "${entry%%:*}" "${entry##*:}" && return 0
    done
    [ -d "$BASE/.lock" ] # keep stale lock recovery
}

setup() {
    # One installed game should not launch stat and rm for every absent one.
    needs_setup "$1" "$3" || return 0
    pkg=$1; rel=$2; sn=$3
    migrate "$pkg" "$sn" || return 0
    d=$BASE/$sn; img=$d/dl.img; in=$d/inner
    lower=$MEDIA/$pkg/$rel; view=$VIEW/$pkg/$rel
    uid=$(uid_of "$pkg")
    if [ -z "$uid" ]; then
        # no disk to remove (the image failed and its directory went): still forget the failures, a reinstall starts afresh
        [ -d "$d" ] || { rm -f "$BASE/.$pkg.note" "$BASE/.$pkg.fails"; return 0; }
        drop "$sn" && rm -f "$BASE/.$pkg.note" "$BASE/.$pkg.fails" && say "$pkg: not installed any more, disk removed"
        return 0
    fi
    gave_up "$pkg" && return 0
    if mounted "$view"; then
        # still good unless the app's data was cleared under it or the image went read-only on an error
        if [ -d "$lower" ] && ! read_only "$in"; then
            recover_plain # an off stopped during its copy, with the disk still up: only that copy goes
            note "$pkg" "on its disk"
            return 0
        fi
        running "$uid" && return 0
        if [ -f "$d/adopted" ] && [ -d "$lower" ]; then
            note "$pkg" "the disk is read-only, image kept"
            return 0
        fi
        drop "$sn" || return 0
    fi
    running "$uid" && return 0
    [ -d "$VIEW" ] || return 0
    recover_plain || { note "$pkg" "cannot adopt the plain download"; return 0; }
    # off gave everything back but could not delete the disk: only the plain folder counts
    if [ -f "$d/returned" ]; then drop "$sn" || { note "$pkg" "$OLD_DISK_BUSY"; return 0; }; fi
    if [ ! -d "$lower" ]; then
        drop "$sn" || return 0
        mkpath "$pkg" "$rel" "$uid" || { note "$pkg" "cannot make ${lower#$R}"; return 0; }
    fi
    kept=kept
    if [ -f "$img" ] && tune2fs -l "$img" 2>/dev/null | grep -q "^Filesystem state:.*error"; then
        if [ -f "$d/adopted" ]; then
            note "$pkg" "the image has file system errors, image kept"
            return 0
        fi
        say "$pkg: the image has file system errors, starting a new one"
        drop "$sn" || return 0
    fi
    if [ ! -f "$img" ]; then
        [ ! -f "$d/adopted" ] || { note "$pkg" "missing image, plain folder kept"; return 0; }
        free=$(df -k "$R/data" 2>/dev/null | awk 'NR == 2 { print $4 }')
        if [ "${free:-0}" -lt $MIN_FREE_KB ]; then note "$pkg" "less than 2 GB free on /data, no disk"; return 0; fi
        mkdir -p "$in" && truncate -s $SIZE "$img" && chmod 600 "$img" &&
            mke2fs -F -q -t ext4 -b 4096 -m 0 -J size=512 "$img" > /dev/null 2>&1 || {
            rm -rf "$d"; note "$pkg" "cannot make the image"; count_fail "$pkg" "cannot make the image"; return 0; }
        kept=new
    fi
    if ! open_image "$sn"; then
        if [ -f "$d/adopted" ]; then
            note "$pkg" "cannot mount the image, image kept"
            count_fail "$pkg" "cannot mount the image"
            return 0
        fi
        # the game downloads again what was in flight
        say "$pkg: the image does not mount (${OPEN_ERR:-no message}), starting a new one"
        drop "$sn"
        count_fail "$pkg" "the image does not mount (${OPEN_ERR:-no message})"
        return 0
    fi
    mkdir -p "$in/lower" "$in/work" || return 0
    o=$(stat -c %u:%g "$lower"); m=$(stat -c %a "$lower"); c=$(label_of "$lower")
    if ! prepare_upper; then
        note "$pkg" "cannot adopt the plain download"
        umount "$in"
        count_fail "$pkg" "cannot adopt the plain download"
        return 0
    fi
    for x in "$in/lower" "$in/upper"; do
        chown "$o" "$x" && chmod "$m" "$x" && chcon "$c" "$x" || { note "$pkg" "cannot label the disk"; umount "$in"; count_fail "$pkg" "cannot label the disk"; return 0; }
    done
    # a volatile overlay refuses to mount again while this marker of its last mount is there; what is under it is
    # the journalled ext4, consistent after any stop
    rm -rf "$in/work/work/incompat"
    # A large import can outlast the initial check.
    if [ -d "$HOLD" ] || running "$uid"; then umount "$in"; return 0; fi
    echo "$view" > "$d/view" || { umount "$in"; return 0; }
    if err=$(mount -t overlay overlay -o "lowerdir=$in/lower,upperdir=$in/upper,workdir=$in/work,volatile" "$view" 2>&1); then
        rm -f "$BASE/.$pkg.fails"
        note "$pkg" "on its disk"
        say "$pkg: disk mounted ($kept image)"
    else
        umount "$in"
        msg="cannot mount the disk on ${view#$R} ($(flat "$err"))"
        note "$pkg" "$msg"
        count_fail "$pkg" "$msg"
    fi
}

# Shutdown (ModAVD/ModAVD#537). Leaving the overlay up pins the inner mount
# and hence /data, even if init unmounts inner. Unlike off, never open, copy,
# migrate or delete an image. Use LIST and the kernel's mount table, not a
# saved view path. Another mount at the same path must stay untouched.
release_disk() {
    d=$BASE/$3; in=$d/inner; view=$VIEW/$1/$2
    [ -f "$d/dl.img" ] || return 0
    loop=$(loop_of "$d/dl.img")
    # Either layer may already be gone. Reject stacked or unrelated mounts.
    layers=$(awk -v v="${view#$R}" -v m="${in#$R}" -v upper="$in/upper" -v dev="$loop" '
        $5 == v {
            if (vseen++ || $(NF-2) != "overlay" || !index("," $NF ",", ",upperdir=" upper ",")) exit 1
            print "view"
        }
        $5 == m {
            if (mseen++ || $(NF-2) != "ext4" || $(NF-1) != dev) exit 1
            print "inner"
        }' "$MI") || return 1
    case "$layers" in *view*)
        # A downloader can be between writes. Detaching under it would
        # send the next write to the plain folder and split its progress.
        # Only the manager (after HOME) may stop this mount's owner.
        uid=$(uid_of "$1")
        if [ -n "$uid" ] && running "$uid"; then
            [ "$4" = release ] && [ -n "$loop" ] &&
                [ -z "$(getprop sys.shutdown.requested 2>/dev/null)" ] &&
                timeout 1 am force-stop --user 0 "$1" && ! running "$uid" || return 1
        fi
        umount "$view" || return 1
    esac
    case "$layers" in *inner*) umount "$in" || return 1 ;; esac
    # Toybox umount normally frees the loop. Recheck before detaching a leftover.
    if [ -n "$loop" ] && [ "$(loop_of "$d/dl.img")" = "$loop" ]; then
        losetup -d "$loop" || return 1
    fi
}

release() {
    [ -d "$BASE" ] || return 0
    mkdir -p "$HOLD" || return 1
    # Let an in-flight setup finish instead of killing a watcher mid-format.
    i=0
    until mkdir "$BASE/.lock" 2>/dev/null; do
        if [ "$i" -ge 4 ]; then say "disk setup still busy"; return 1; fi
        sleep 0.1; i=$((i + 1))
    done
    trap 'rmdir "$BASE/.lock" 2>/dev/null' EXIT
    failed=0
    for e in $LIST; do
        pkg=${e%%:*}; rest=${e#*:}
        for sn in "${rest#*:}" "$pkg"; do
            release_disk "$pkg" "${rest%%:*}" "$sn" "$1" || { say "$pkg: disk still busy"; failed=1; }
        done
    done
    return "$failed"
}

# A large seed or handback can take longer than the stale-lock timeout.
# Respect a live owner even then, including when off stops the watcher.
lock_disk() {
    if ! mkdir "$BASE/.lock" 2>/dev/null; then
        owner=$(cat "$BASE/.lock/owner" 2>/dev/null)
        case "$owner" in
            ''|*[!0-9]*) [ -n "$(find "$BASE/.lock" -maxdepth 0 -mmin +1 2>/dev/null)" ] || return 1 ;;
            *) kill -0 "$owner" 2>/dev/null && return 1 ;;
        esac
        unlock_disk && mkdir "$BASE/.lock" 2>/dev/null || return 1
    fi
    echo "$$" > "$BASE/.lock/owner"
}

unlock_disk() {
    rm -f "$BASE/.lock/owner" && rmdir "$BASE/.lock"
}

pass() {
    needs_pass || return 0
    mkdir -p "$BASE" || return 1
    lock_disk || return 0
    for e in $LIST; do
        [ -d "$HOLD" ] && break
        rest=${e#*:}
        setup "${e%%:*}" "${rest%%:*}" "${rest#*:}"
    done
    unlock_disk
}

watchers() { pgrep -f "$TAG.sh watch"; }

# The manager stops waiting after 90 s. The next message then meets a closed pipe, and that must not end the work with
# the lock held and the other games not looked at.
trap '' PIPE

case "$1" in
daemon)
    if [ -z "$(watchers)" ] && [ ! -d "$HOLD" ]; then
        # first call of this boot: nothing of the last boot is running any more
        rmdir "$BASE/.lock" "$BASE"/.release-* 2>/dev/null
        rm -f "$BASE"/.*.note "$BASE"/.*.fails 2>/dev/null
    fi
    i=0
    while [ ! -d "$VIEW" ] && [ $i -lt 20 ]; do sleep 1; i=$((i + 1)); done
    pass
    [ -n "$(watchers)" ] || { nohup setsid sh "$0" watch > /dev/null 2>&1 & }
    i=0
    while [ $i -lt 10 ] && [ -z "$(watchers)" ]; do sleep 0.1; i=$((i + 1)); done
    ;;
watch)
    for p in $(watchers); do
        [ "$p" -lt $$ ] && exit 0
    done
    tick=0; paused=0
    while true; do
        # Shutdown can end adbd in less than one TICK. Cover shutdown from
        # Android itself and retry a manager release that met a busy disk.
        if [ -n "$(getprop sys.shutdown.requested 2>/dev/null)" ]; then
            # Android may still be stopping the app. Each attempt drops
            # its own lock on exit so the next one can try again.
            for attempt in 1 2 3 4; do
                (release "$1") && exit 0
                [ "$attempt" = 4 ] && exit 1
                sleep 0.25
            done
        fi
        if [ -d "$HOLD" ]; then
            paused=$((paused + 1))
            # The manager's shutdown may have been cancelled.
            [ "$paused" -lt 10 ] || rmdir "$HOLD" 2>/dev/null
        elif [ "$tick" -ge "$TICK" ]; then
            pass
            tick=0; paused=0
        fi
        sleep 1
        tick=$((tick + 1))
    done
    ;;
release)
    release "$1"
    ;;
once)
    pass
    ;;
off)
    mkdir -p "$BASE" && lock_disk || { say "disk setup still busy"; exit 1; }
    trap 'unlock_disk' EXIT
    for p in $(watchers); do [ "$p" != "$$" ] && kill "$p"; done
    failed=0
    for e in $LIST; do
        pkg=${e%%:*}; rest=${e#*:}; rel=${rest%%:*}; sn=${rest#*:}
        migrate "$pkg" "$sn" || { say "$pkg: disk in use, kept"; failed=1; continue; }
        d=$BASE/$sn; lower=$MEDIA/$pkg/$rel
        [ -d "$d" ] || { rm -f "$BASE/.$pkg.note" "$BASE/.$pkg.fails"; continue; }
        uid=$(uid_of "$pkg")
        if [ -n "$uid" ] && running "$uid"; then
            say "$pkg: running, its disk stays until the next boot"
            continue
        fi
        recover_plain || { say "$pkg: cannot restore its plain folder, disk kept"; failed=1; continue; }
        # hand the downloads in flight back to the plain folder, unless an earlier off did and only the disk is left
        if [ ! -f "$d/returned" ] && [ -n "$uid" ] && [ -d "$lower" ] && [ -f "$d/dl.img" ]; then
            # A disk that cannot be read is not an empty one: keep it and say why.
            if ! open_image "$sn"; then
                say "$pkg: cannot read its disk (${OPEN_ERR:-no message}), disk kept"
                failed=1
                continue
            fi
            # Only a listing that ran to its end says whether there is anything: an I/O error must not read as
            # an empty disk and delete the image with what it holds.
            # An import that was never published has nothing to give back: the game has only ever used the plain
            # folder. There may be no upper to list then.
            list=$d/.list; has=
            if [ ! -d "$d/inner/.incoming" ]; then
                if ! find "$d/inner/upper" -mindepth 1 -print > "$list" 2>/dev/null; then
                    rm -f "$list"
                    say "$pkg: cannot list its disk, disk kept"
                    failed=1
                    continue
                fi
                if [ -s "$list" ] || [ -f "$d/adopted" ]; then has=1; fi
                rm -f "$list"
            fi
            if [ -n "$has" ]; then
                if ! can_return; then
                    # A different download may have started while no disk was mounted.
                    say "$pkg: a download is under way in the plain folder, keeping it and the disk"
                    failed=1
                    continue
                fi
                return_download || { say "$pkg: $RETURN_ERR"; failed=1; continue; }
            fi
        fi
        if drop "$sn"; then
            rm -f "$BASE/.$pkg.note" "$BASE/.$pkg.fails"
            say "$pkg: disk removed"
        else
            [ ! -f "$d/returned" ] || note "$pkg" "$OLD_DISK_BUSY" # status must not say "on its disk" any more
            say "$pkg: could not remove its disk, kept"
            failed=1
        fi
    done
    [ "$failed" = 0 ] || exit 1
    ;;
status)
    echo "watchers: $(watchers | tr '\n' ' ')"
    for e in $LIST; do
        pkg=${e%%:*}
        if [ -z "$(uid_of "$pkg")" ]; then echo "$pkg: not installed"; continue; fi
        echo "$pkg: $(cat "$BASE/.$pkg.note" 2>/dev/null || echo "nothing done yet")"
    done
    ;;
*)
    echo "usage: $0 daemon|watch|once|release|off|status"
    exit 2
    ;;
esac
