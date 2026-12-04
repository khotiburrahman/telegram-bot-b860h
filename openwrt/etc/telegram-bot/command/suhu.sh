#!/bin/sh

TEMP_RAW=""
for p in /sys/class/thermal/thermal_zone0/temp /sys/class/thermal/thermal_zone1/temp; do
	if [ -r "$p" ]; then
		TEMP_RAW=$(cat "$p" 2>/dev/null)
		break
	fi
done

if [ -n "$TEMP_RAW" ]; then
	if [ "$TEMP_RAW" -gt 1000 ] 2>/dev/null; then
		TEMP_C=$((TEMP_RAW / 1000))
	else
		TEMP_C="$TEMP_RAW"
	fi
	echo "Suhu B860H saat ini: ${TEMP_C}°C"
else
	echo "Sensor suhu tidak terbaca"
fi
