#!/bin/sh

# Koordinat sekitar Tandan Sari, Tapung Hilir, Kampar, Riau
LAT="0.88"
LON="101.05"

URL="https://api.open-meteo.com/v1/forecast?latitude=${LAT}&longitude=${LON}&current=temperature_2m,relative_humidity_2m,apparent_temperature,precipitation,weather_code,wind_speed_10m,wind_direction_10m&minutely_15=temperature_2m,precipitation,precipitation_probability,weather_code&hourly=temperature_2m,precipitation_probability,weather_code&forecast_days=2&forecast_minutely_15=16&timezone=Asia%2FJakarta"

fetch_json() {
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL --max-time 10 "$1"
    elif command -v wget >/dev/null 2>&1; then
        wget -qO- -T 10 "$1"
    else
        echo "ERR_NO_CLIENT"
        return 1
    fi
}

extract_curr() {
    printf '%s\n' "$1" \
        | sed -n 's/.*"current":{[^}]*"'"$2"'"[[:space:]]*:[[:space:]]*\([-0-9.]*\).*/\1/p' \
        | head -n 1
}

extract_arr_idx() {
    json="$1"
    block="$2"
    key="$3"
    idx="$4"
    printf '%s\n' "$json" | awk -v blk="\"$block\":{" -v k="\"$key\":[" -v i="$idx" '
    {
        p = index($0, blk)
        if (p > 0) {
            s = substr($0, p + length(blk))
            q = index(s, k)
            if (q > 0) {
                s = substr(s, q + length(k))
                r = index(s, "]")
                if (r > 0) s = substr(s, 1, r - 1)
                n = split(s, a, ",")
                if (i + 1 <= n) {
                    gsub(/^[[:space:]"]+|[[:space:]"]+$/, "", a[i + 1])
                    print a[i + 1]
                }
            }
        }
    }' | head -n 1
}

find_time_idx() {
    json="$1"
    block="$2"
    target="$3"
    printf '%s\n' "$json" | awk -v blk="\"$block\":{" -v t="$target" '
    {
        p = index($0, blk)
        if (p > 0) {
            s = substr($0, p + length(blk))
            q = index(s, "\"time\":[")
            if (q > 0) {
                s = substr(s, q + 8)
                r = index(s, "]")
                if (r > 0) s = substr(s, 1, r - 1)
                n = split(s, a, ",")
                for (i = 1; i <= n; i++) {
                    gsub(/^[[:space:]"]+|[[:space:]"]+$/, "", a[i])
                    if (a[i] == t) {
                        print i - 1
                        exit
                    }
                }
            }
        }
    }'
}

weather_desc() {
    case "$1" in
        0)        echo "☀️ Cerah" ;;
        1|2)      echo "🌤️ Cerah Berawan" ;;
        3)        echo "☁️ Berawan" ;;
        45|48)    echo "🌫️ Berkabut" ;;
        51|53|55) echo "🌦️ Gerimis" ;;
        56|57)    echo "🌧️ Gerimis Beku" ;;
        61|63|65) echo "🌧️ Hujan" ;;
        66|67)    echo "🌨️ Hujan Beku" ;;
        71|73|75|77) echo "❄️ Salju" ;;
        80|81|82) echo "🌦️ Hujan Lokal" ;;
        85|86)    echo "🌨️ Hujan Salju" ;;
        95)       echo "⛈️ Badai Petir" ;;
        96|99)    echo "⛈️ Badai Petir & Es" ;;
        *)        echo "🌡️ Kode $1" ;;
    esac
}

wind_dir_text() {
    deg=$(printf '%.0f' "$1" 2>/dev/null)
    [ -z "$deg" ] && echo "Tidak diketahui" && return
    deg=$((deg % 360))

    if [ "$deg" -ge 338 ] || [ "$deg" -lt 23 ]; then
        echo "⬅️ Utara > Selatan"
    elif [ "$deg" -lt 68 ]; then
        echo "↖️ Timur Laut > Barat Daya"
    elif [ "$deg" -lt 113 ]; then
        echo "⬆️ Timur > Barat"
    elif [ "$deg" -lt 158 ]; then
        echo "↗️ Tenggara > Barat Laut"
    elif [ "$deg" -lt 203 ]; then
        echo "➡️ Selatan > Utara"
    elif [ "$deg" -lt 248 ]; then
        echo "↘️ Barat Daya > Timur Laut"
    elif [ "$deg" -lt 293 ]; then
        echo "⬇️ Barat > Timur"
    else
        echo "↙️ Barat Laut > Tenggara"
    fi
}


format_hour() {
    offset="$1"
    label="$2"
    i=$((H_IDX + offset))

    t=$(extract_arr_idx "$RAW_JSON" "hourly" "temperature_2m" "$i")
    p=$(extract_arr_idx "$RAW_JSON" "hourly" "precipitation_probability" "$i")
    c=$(extract_arr_idx "$RAW_JSON" "hourly" "weather_code" "$i")
    [ -z "$p" ] || [ "$p" = "null" ] && p="0"

    if [ -n "$t" ] && [ "$t" != "null" ]; then
        echo "${label} : $(weather_desc "$c") | ${t}°C | 💧${p}%"
    else
        echo "${label} : Data tidak tersedia"
    fi
}

# --- Eksekusi Utama ---
RAW_JSON=$(fetch_json "$URL")

if [ "$RAW_JSON" = "ERR_NO_CLIENT" ]; then
    echo "⚠️ Gagal: curl atau wget tidak tersedia."
    exit 1
fi

if [ -z "$RAW_JSON" ]; then
    echo "⚠️ Gagal mengambil data cuaca Tandan Sari."
    exit 1
fi

TEMP=$(extract_curr "$RAW_JSON" "temperature_2m")
FEELS=$(extract_curr "$RAW_JSON" "apparent_temperature")
HUMIDITY=$(extract_curr "$RAW_JSON" "relative_humidity_2m")
PRECIP=$(extract_curr "$RAW_JSON" "precipitation")
WIND=$(extract_curr "$RAW_JSON" "wind_speed_10m")
WIND_DIR=$(extract_curr "$RAW_JSON" "wind_direction_10m")
WCODE=$(extract_curr "$RAW_JSON" "weather_code")
CURR_TIME=$(printf '%s\n' "$RAW_JSON" \
    | sed -n 's/.*"current":{[^}]*"time"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' \
    | head -n 1)

if [ -z "$TEMP" ]; then
    echo "⚠️ Format respon cuaca tidak sesuai."
    exit 1
fi

# Peluang hujan saat ini & +30 menit
RAIN_NOW=$(extract_arr_idx "$RAW_JSON" "minutely_15" "precipitation_probability" "0")
[ -z "$RAIN_NOW" ] || [ "$RAIN_NOW" = "null" ] && RAIN_NOW="0"

T_30M=$(extract_arr_idx "$RAW_JSON" "minutely_15" "temperature_2m" "2")
P_30M=$(extract_arr_idx "$RAW_JSON" "minutely_15" "precipitation_probability" "2")
C_30M=$(extract_arr_idx "$RAW_JSON" "minutely_15" "weather_code" "2")
[ -z "$P_30M" ] || [ "$P_30M" = "null" ] && P_30M="0"

# Index jam saat ini untuk +1j, +2j, +3j
CURR_HOUR=$(printf '%s' "$CURR_TIME" | sed 's/:[0-9][0-9]$/:00/')
H_IDX=$(find_time_idx "$RAW_JSON" "hourly" "$CURR_HOUR")
[ -z "$H_IDX" ] && H_IDX=0

ARAH_ANGIN=$(wind_dir_text "$WIND_DIR")

# --- Output Telegram (Plain Text) ---
echo "🌤️ CUACA TANDAN SARI"
echo "━━━━━━━━━━━━━━━━━━━━"
echo "Kondisi   : $(weather_desc "$WCODE")"
echo "Suhu      : ${TEMP}°C (Terasa ${FEELS}°C)"
echo "Plg Hujan : ${RAIN_NOW}%"
echo "Kelembaban: ${HUMIDITY}%"
echo "Curah Hjn : ${PRECIP} mm"
echo "Angin     : ${WIND} km/jam"
echo "Arah Angin: ${ARAH_ANGIN} (${WIND_DIR}°)"
echo ""
echo "🕒 PRAKIRAAN KE DEPAN"
echo "━━━━━━━━━━━━━━━━━━━━"
echo "+30m : $(weather_desc "$C_30M") | ${T_30M}°C | 💧${P_30M}%"
format_hour 1 "+1j "
format_hour 2 "+2j "
format_hour 3 "+3j "
