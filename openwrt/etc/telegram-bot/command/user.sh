#!/bin/sh

LEASE_FILE="/tmp/dhcp.leases"
STATE_FILE="/tmp/lan_state.db"      # ip|mac|hostname|status|last_seen_epoch
EVENTS_FILE="/tmp/lan_events.log"   # ditulis HANYA jika ada perubahan
WORKER_SCRIPT="/tmp/lan_user_worker.sh"
WORKER_PID="/tmp/lan_user_worker.pid"
MAX_EVENTS=200

[ -f "$STATE_FILE" ] || touch "$STATE_FILE"
[ -f "$EVENTS_FILE" ] || touch "$EVENTS_FILE"

fmt_ago() {
    seen="$1"
    is_online="${2:-0}"
    [ -z "$seen" ] || [ "$seen" -le 0 ] && { echo "belum pernah"; return; }
    diff=$((NOW - seen))
    [ "$diff" -lt 0 ] && diff=0

    if [ "$is_online" -eq 1 ] && [ "$diff" -lt 15 ]; then
        echo "sekarang"
    elif [ "$diff" -lt 60 ]; then
        echo "${diff} dtk lalu"
    elif [ "$diff" -lt 3600 ]; then
        echo "$((diff / 60))m lalu"
    elif [ "$diff" -lt 86400 ]; then
        echo "$((diff / 3600))j $((diff % 3600 / 60))m lalu"
    else
        echo "$((diff / 86400)) hari $((diff % 86400 / 3600))j lalu"
    fi
}

fmt_rem() {
    exp="$1"
    rem=$((exp - NOW))
    if [ "$rem" -le 0 ]; then
        echo "habis"
    elif [ "$rem" -lt 3600 ]; then
        echo "$((rem / 60))m"
    else
        echo "$((rem / 3600))j $((rem % 3600 / 60))m"
    fi
}

generate_worker() {
    cat <<'EOF' > "$WORKER_SCRIPT"
#!/bin/sh

LEASE_FILE="/tmp/dhcp.leases"
STATE_FILE="/tmp/lan_state.db"
EVENTS_FILE="/tmp/lan_events.log"
MAX_EVENTS=200
INTERVAL="${1:-3}"

[ -f "$STATE_FILE" ] || touch "$STATE_FILE"
[ -f "$EVENTS_FILE" ] || touch "$EVENTS_FILE"

probe_ip() {
    if ping -c 3 -W 1 "$1" >/dev/null 2>&1; then
        echo "ONLINE"
    else
        echo "OFFLINE"
    fi
}

get_prev_row() {
    awk -F'|' -v k="$1" '$1 == k {print $0; exit}' "$STATE_FILE"
}

status_label() {
    case "$1" in
        ONLINE)  echo "Online" ;;
        OFFLINE) echo "Offline" ;;
        *)       echo "$1" ;;
    esac
}

while true; do
    if [ ! -f "$LEASE_FILE" ]; then
        sleep "$INTERVAL"
        continue
    fi

    NOW=$(date +%s)
    TS_TIME=$(date "+%H:%M:%S")
    WORK_DIR="/tmp/lan_probe_$$"
    mkdir -p "$WORK_DIR"

    idx=0
    while read -r _expiry mac ip hostname _client_id; do
        [ -z "$ip" ] && continue
        idx=$((idx + 1))

        if [ -z "$hostname" ] || [ "$hostname" = "*" ]; then
            label="$ip"
            disp_host="unknown"
        else
            label="$hostname"
            disp_host="$hostname"
        fi

        (
            cur_status=$(probe_ip "$ip")
            prev_row=$(get_prev_row "$ip")

            prev_status=$(echo "$prev_row" | awk -F'|' '{print $4}')
            prev_seen=$(echo "$prev_row" | awk -F'|' '{print $5}')

            if [ "$cur_status" = "ONLINE" ]; then
                new_seen="$NOW"
            else
                new_seen="${prev_seen:-0}"
            fi

            cur_lbl=$(status_label "$cur_status")

            if [ -z "$prev_status" ] || [ "$prev_status" != "$cur_status" ]; then
                printf "[%s] %s > %s\n" "$TS_TIME" "$label" "$cur_lbl" > "$WORK_DIR/ev_$idx"
            fi

            printf "%s|%s|%s|%s|%s\n" "$ip" "$mac" "$disp_host" "$cur_status" "$new_seen" > "$WORK_DIR/st_$idx"
        ) &
    done < "$LEASE_FILE"

    wait

    if ls "$WORK_DIR"/st_* >/dev/null 2>&1; then
        cat "$WORK_DIR"/st_* > "${STATE_FILE}.tmp" && mv "${STATE_FILE}.tmp" "$STATE_FILE"
    fi

    if ls "$WORK_DIR"/ev_* >/dev/null 2>&1; then
        cat "$WORK_DIR"/ev_* >> "$EVENTS_FILE"
        line_cnt=$(wc -l < "$EVENTS_FILE" 2>/dev/null || echo 0)
        if [ "$line_cnt" -gt "$MAX_EVENTS" ]; then
            tail -n "$MAX_EVENTS" "$EVENTS_FILE" > "${EVENTS_FILE}.tmp" && mv "${EVENTS_FILE}.tmp" "$EVENTS_FILE"
        fi
    fi

    rm -rf "$WORK_DIR"
    sleep "$INTERVAL"
done
EOF
    chmod +x "$WORKER_SCRIPT"
}

start_daemon() {
    interval="${1:-3}"
    if [ -f "$WORKER_PID" ] && kill -0 "$(cat "$WORKER_PID")" 2>/dev/null; then
        exit 0
    fi

    generate_worker
    "$WORKER_SCRIPT" "$interval" >/dev/null 2>&1 &
    echo "$!" > "$WORKER_PID"
    wait "$(cat "$WORKER_PID")" 2>/dev/null
}

stop_daemon() {
    if [ -f "$WORKER_PID" ]; then
        pid=$(cat "$WORKER_PID")
        kill "$pid" 2>/dev/null
        rm -f "$WORKER_PID"
    fi
    rm -rf "$WORKER_SCRIPT" /tmp/lan_probe_*
}

show_report() {
    limit="${1:-8}"
    NOW=$(date +%s)

    [ -f "$LEASE_FILE" ] || { echo "⚠️ DHCP Leases tidak ditemukan"; exit 1; }
    [ -f "$STATE_FILE" ] || { echo "⚠️ Data belum tersedia. Pastikan daemon berjalan."; exit 1; }

    OUT_DIR="/tmp/lan_rep_$$"
    mkdir -p "$OUT_DIR"
    trap 'rm -rf "$OUT_DIR"' EXIT

    idx=0
    while read -r expiry mac ip hostname _client_id; do
        [ -z "$ip" ] && continue
        idx=$((idx + 1))

        if [ -z "$hostname" ] || [ "$hostname" = "*" ]; then
            name="$ip"
        else
            name="$hostname"
        fi

        row=$(awk -F'|' -v k="$ip" '$1 == k {print $0; exit}' "$STATE_FILE")
        status=$(echo "$row" | awk -F'|' '{print $4}')
        last_seen=$(echo "$row" | awk -F'|' '{print $5}')

        [ -z "$status" ] && status="UNKNOWN"
        rem_lease=$(fmt_rem "$expiry")

        if [ "$status" = "ONLINE" ]; then
            ago=$(fmt_ago "$last_seen" 1)
            printf "🟢 %s\n🌐 IP: %s\n🔒 MAC: %s\n⏱ Online: %s | Lease: %s\n-------------------------\n" \
                "$name" "$ip" "$mac" "$ago" "$rem_lease" > "$OUT_DIR/on_$idx"
        else
            ago=$(fmt_ago "$last_seen" 0)
            printf "🔴 %s\n🌐 IP: %s\n🔒 MAC: %s\n⏱ Last: %s | Lease: %s\n-------------------------\n" \
                "$name" "$ip" "$mac" "$ago" "$rem_lease" > "$OUT_DIR/off_$idx"
        fi
    done < "$LEASE_FILE"

    echo "📡 Status User LAN"
    echo "---------------------------------"
    echo ""
    echo "========================="
    echo "👥 User Aktif Saat Ini:"
    if ls "$OUT_DIR"/on_* >/dev/null 2>&1; then
        cat "$OUT_DIR"/on_*
    else
        echo "   (Tidak ada)"
        echo "-------------------------"
    fi

    echo ""
    echo "🔴 User Nonaktif:"
    if ls "$OUT_DIR"/off_* >/dev/null 2>&1; then
        cat "$OUT_DIR"/off_*
    else
        echo "   (Tidak ada)"
        echo "-------------------------"
    fi

    echo ""
    echo "🕒 Perubahan Terakhir:"
    if [ -s "$EVENTS_FILE" ]; then
        tail -n "$limit" "$EVENTS_FILE"
    else
        echo "   (Belum ada perubahan status)"
    fi
}

case "${1:-report}" in
    daemon)
        start_daemon "${2:-3}"
        ;;
    stop)
        stop_daemon
        ;;
    report|user|*)
        show_report "${2:-8}"
        ;;
esac
