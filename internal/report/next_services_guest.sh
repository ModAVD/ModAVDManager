# Emit a short allowlisted protocol, never raw files or process arguments.
export LC_ALL=C
cd /data/adb/modules || exit 1
[ -d modavd ] && [ ! -L modavd ] && cd modavd || exit 1
boot=$(cat /proc/sys/kernel/random/boot_id) || exit 1
safe_file() { [ -f "$1" ] && [ ! -L "$1" ]; }
mtime() { stat -c %Y "$1" 2>/dev/null || echo -; }
printf 'next-services-v1\nboot %s\n' "$boot"
for service in proxy cleanup; do
  path="service-$service.ready"
  if safe_file "$path"; then
    value=$(head -c 65 "$path" 2>/dev/null)
    case "$value" in
      *:ready|*:failed)
        id=${value%:*}
        case "$id" in
          ''|*[!a-f0-9-]*) value=invalid ;;
        esac
        [ "${#id}" -eq 36 ] || value=invalid
        ;;
      *) value=invalid ;;
    esac
    printf '%s %s %s\n' "$service" "$value" "$(mtime "$path")"
  else
    printf '%s missing -\n' "$service"
  fi
  path="service-$service.log-result"
  if safe_file "$path"; then
    result=$(head -c 97 "$path" 2>/dev/null | awk -F: -v b="$boot" '
      NR == 1 && $1 == b && $2 ~ /^[0-9][0-9]?[0-9]?$/ &&
        $3 ~ /^(none|permission|unavailable|other)$/ && NF == 3 {candidate=$2 " " $3}
      END {if (NR == 1 && candidate != "") print candidate}')
    [ -z "$result" ] || printf 'writer-%s %s\n' "$service" "$result"
  fi
done
if [ -d proxy ] && [ ! -L proxy ] && cd proxy; then
  printf 'proxy-dir present\n'
  # Cross-check the PID stored in the daemon lock with the exact module executable.
  pid=''
  if safe_file proxyd.lock; then pid=$(head -c 12 proxyd.lock 2>/dev/null); fi
  case "$pid" in
    ''|*[!0-9]*) printf 'proxy-pid unavailable\n' ;;
    *)
      exe=$(readlink "/proc/$pid/exe" 2>/dev/null)
      case "$exe" in
        "$PWD/modavd-proxyd") printf 'proxy-pid %s\n' "$pid" ;;
        *) printf 'proxy-pid unverified\n' ;;
      esac
      ;;
  esac
  if safe_file state.json; then
    printf 'proxy-state present\n'
    # Size-check the named regular file, then bound the actual read as well.
    # Parsing happens in the guest; no raw state or arbitrary JSON value crosses ADB.
    state_max=32768
    state_size=$(stat -c %s state.json 2>/dev/null)
    case "$state_size" in
      ''|*[!0-9]*) printf 'proxy-state-read invalid\n' ;;
      *)
        if [ "$state_size" -le "$state_max" ] 2>/dev/null; then
          # Capture one binary-safe bounded snapshot in ASCII, not raw shell
          # text: substitutions lose NUL/trailing newline and Android awk
          # can count code points even with LC_ALL=C.
          packed=$(head -c "$((state_max + 1))" state.json 2>/dev/null | base64 | tr -d '\r\n')
          case "$packed" in *==) pad=2 ;; *=) pad=1 ;; *) pad=0 ;; esac
          bytes=$(( ${#packed} / 4 * 3 - pad ))
          if [ "$bytes" -gt "$state_max" ]; then
            printf 'proxy-state-read oversized\n'
          elif [ "$bytes" -ne "$state_size" ] || [ "$bytes" -le 0 ]; then
            printf 'proxy-state-read invalid\n'
          else
            # Count actual bytes in the same decoded snapshot. Refuse literal
            # control bytes that might otherwise be discarded by a text parser.
            # Toybox treats a dash between two escaped bytes as literal.
            consumed=$(printf '%s' "$packed" | base64 -d | tr -d '\000\001\002\003\004\005\006\007\010\013\014\016\017\020\021\022\023\024\025\026\027\030\031\032\033\034\035\036\037' | wc -c)
            if [ "$consumed" -eq "$bytes" ] 2>/dev/null; then
              { printf '%s' "$packed" | base64 -d && printf '\001next-state-end'; } |
                awk -v RS="$(printf '\001')" @STATE_JSON_AWK@
            else
              printf 'proxy-state-read invalid\n'
            fi
          fi
        else
          printf 'proxy-state-read oversized\n'
        fi
        ;;
    esac
  else
    printf 'proxy-state missing\n'
  fi
  if safe_file proxyd.log; then
    printf 'proxy-log present\n'
    # Retain only known event categories; even recognizable lines may carry credentials or traffic.
    tail -c 8192 proxyd.log 2>/dev/null | tail -n 12 | awk '
      /启动（modavd-proxyd/ {print "proxy-event started"; next}
      /新配置用不了/ {print "proxy-event invalid-config"; next}
      /换配置：/ {print "proxy-event reloaded"; next}
      /规则挂不上/ {print "proxy-event rules-failed"; next}
      /规则少了/ {print "proxy-event rules-missing"; next}
      /写不了状态/ {print "proxy-event state-write-failed"; next}
      NF {print "proxy-event redacted"}'
  else
    printf 'proxy-log missing\n'
  fi
else
  printf 'proxy-dir missing\n'
fi
printf 'end %s\n' "$(cat /proc/sys/kernel/random/boot_id 2>/dev/null)"
