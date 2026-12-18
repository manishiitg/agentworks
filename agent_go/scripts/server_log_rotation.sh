#!/usr/bin/env bash
# Rotation of the local server log at each start (sourced by run_server_with_logging.sh).
#
# rotate_server_log PATH [MAX_TOTAL_MB] [MAX_AGE_HOURS]
#   Moves PATH to PATH.1 (PATH.1 is always the previous start; older starts shift up to PATH.2, PATH.3, ...), then
#   removes the oldest copies once the kept copies together pass MAX_TOTAL_MB or a copy was last written more than
#   MAX_AGE_HOURS ago. The previous start is always kept. Prints one summary line for the new log.
#
# It used to keep only the last three starts, so a few quick restarts deleted the day's evidence (team health 18 Dec:
# four restarts in 27 minutes removed 20 hours of log).
rotate_server_log() {
    local path="$1" max_mb="${2:-150}" max_age_h="${3:-48}"
    [ -s "$path" ] || return 0
    local n=1
    while [ -e "$path.$n" ]; do n=$((n + 1)); done
    while [ "$n" -gt 1 ]; do
        mv "$path.$((n - 1))" "$path.$n"
        n=$((n - 1))
    done
    mv "$path" "$path.1"

    local limit=$((max_mb * 1024 * 1024)) now total=0 kept=0 removed=0 i=1 size mtime
    now=$(date +%s)
    while [ -e "$path.$i" ]; do
        size=$(wc -c < "$path.$i" | tr -d ' ')
        mtime=$(stat -c %Y "$path.$i" 2>/dev/null || stat -f %m "$path.$i")
        if [ "$i" -gt 1 ] && { [ $((total + size)) -gt "$limit" ] || [ $((now - mtime)) -gt $((max_age_h * 3600)) ]; }; then
            while [ -e "$path.$i" ]; do
                rm -f "$path.$i"
                removed=$((removed + 1))
                i=$((i + 1))
            done
            break
        fi
        total=$((total + size))
        kept=$((kept + 1))
        i=$((i + 1))
    done
    echo "[LOG_ROTATE] event=rotated file=$(basename "$path") kept=$kept removed=$removed kept_mb=$((total / 1024 / 1024)) max_mb=$max_mb max_age_h=$max_age_h"
}
