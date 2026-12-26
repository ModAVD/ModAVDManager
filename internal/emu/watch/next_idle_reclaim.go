package watch

// Read-only guest counters shared by boot and periodic host-coordinated cleanup.
const smartMemoryGuestChecks = `
modavd_reclaim_cold_kib() {
  # Inactive(file) is an estimate, not permission to evict all of it.
  # Subtract pending writes conservatively and skip if any counter is absent.
  awk '
    $1 == "Inactive(file):" { cold = $2; c = 1 }
    $1 == "Dirty:" { dirty = $2; d = 1 }
    $1 == "Writeback:" { wb = $2; w = 1 }
    END {
      if (!c || !d || !w || wb > 0) exit 1
      printf "%.0f\n", (cold > dirty ? cold - dirty : 0)
    }
  ' /proc/meminfo
}

modavd_reclaim_sample() {
  # Linux block-layer sectors are 512 bytes. Keep one busy counter per
  # whole disk so parallel devices are not counted as a single busy disk.
  awk '
    FILENAME == "/proc/uptime" { if ($1 ~ /^[0-9.]+$/) printf "T %.0f\n", $1 * 100 }
    FILENAME == "/proc/diskstats" && $3 ~ /^vd[a-z]+$/ && NF >= 14 {
      printf "D %s %.0f %.0f\n", $3, $6 + $10, $13
    }
    FILENAME == "/proc/pressure/io" && $1 == "some" {
      for (i = 2; i <= NF; i++) if ($i ~ /^total=[0-9]+$/) printf "P %.0f\n", substr($i, 7)
    }
  ' /proc/uptime /proc/diskstats /proc/pressure/io
}

modavd_reclaim_quiet() {
  first=$(modavd_reclaim_sample) || return 1
  sleep 5
  last=$(modavd_reclaim_sample) || return 1
  # Ignore isolated requests. Over the five-second window, skip if
  # bandwidth >4 MiB/s, a disk >15% busy, or I/O stalls >5% of elapsed time.
  printf '%s\n--\n%s\n' "$first" "$last" | awk '
    $0 == "--" { later = 1; next }
    $1 == "T" { t[later+0] = $2; times++ }
    $1 == "P" { p[later+0] = $2; pressures++ }
    $1 == "D" && !later { s[$2] = $3; b[$2] = $4; before++ }
    $1 == "D" && later {
      if (!($2 in s) || $3 < s[$2] || $4 < b[$2] || seen[$2]++) bad=1
      sectors += $3 - s[$2]
      busy = $4 - b[$2]
      if (busy > maxbusy) maxbusy = busy
      after++
    }
    END {
      elapsed = t[1] - t[0]
      if (bad || times != 2 || pressures != 2 || !before || before != after ||
          elapsed < 450 || elapsed > 1500 || p[1] < p[0]) exit 2
      if (sectors * 100 > elapsed * 8192 ||
          maxbusy * 10 > elapsed * 15 ||
          p[1] - p[0] > elapsed * 500) exit 1
    }
  '
}


`
