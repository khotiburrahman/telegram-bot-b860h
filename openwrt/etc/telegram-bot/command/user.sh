#!/bin/sh

LEASE_FILE="/tmp/dhcp.leases"
TMP_DIR="/tmp/lan_scan_$$"

mkdir -p "$TMP_DIR"
trap 'rm -rf "$TMP_DIR"' EXIT

if [ ! -f "$LEASE_FILE" ]; then
    echo "⚠️ DHCP Leases tidak ditemukan"
    exit 1
fi

idx=0
while read -r _expiry mac ip hostname _client_id; do
    [ -z "$ip" ] && continue

    idx=$((idx + 1))
    [ -z "$hostname" ] || [ "$hostname" = "*" ] && hostname="unknown"

    # Jalankan 3x ping di background agar paralel & cepat
    (
        if ping -c 3 -W 1 "$ip" >/dev/null 2>&1; then
            printf "🟢 %s\n   IP  : %s\n   MAC : %s\n\n" "$hostname" "$ip" "$mac" > "$TMP_DIR/active_$idx"
        else
            printf "🔴 %s\n   IP  : %s\n   MAC : %s\n\n" "$hostname" "$ip" "$mac" > "$TMP_DIR/inactive_$idx"
        fi
    ) &
done < "$LEASE_FILE"

wait

echo "📡 STATUS USER LAN (3x Ping)"
echo "━━━━━━━━━━━━━━━━━━━━"
echo ""

echo "🔴 USER NONAKTIF"
if ls "$TMP_DIR"/inactive_* >/dev/null 2>&1; then
    cat "$TMP_DIR"/inactive_*
else
    echo "   (Tidak ada)"
    echo ""
fi

echo "━━━━━━━━━━━━━━━━━━━━"
echo ""

echo "🟢 USER AKTIF"
if ls "$TMP_DIR"/active_* >/dev/null 2>&1; then
    cat "$TMP_DIR"/active_*
else
    echo "   (Tidak ada)"
    echo ""
fi
