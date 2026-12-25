#!/bin/sh

LEASE_FILE="/tmp/dhcp.leases"
STATE_FILE="/tmp/lan_state.db"
EVENTS_FILE="/tmp/lan_events.log"
LIMIT="${1:-8}"
NOW=$(date +%s)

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

[ -f "$LEASE_FILE" ] || { echo "⚠️ DHCP Leases tidak ditemukan"; exit 1; }
[ -f "$STATE_FILE" ] || { echo "⚠️ Data belum tersedia. Pastikan telegram-bot berjalan."; exit 1; }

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

    [ -z "$status" ] && status="OFFLINE"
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
    tail -n "$LIMIT" "$EVENTS_FILE"
else
    echo "   (Belum ada perubahan status)"
fi
