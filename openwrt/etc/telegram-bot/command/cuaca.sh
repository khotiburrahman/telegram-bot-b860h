#!/bin/sh

# Contoh command /cuaca: sesuaikan sumber data API/lokal sesuai kebutuhan Anda
# Pastikan cepat dan memiliki timeout agar tidak menggantung.
if command -v curl >/dev/null 2>&1; then
	RES=$(curl -fsS --max-time 6 "https://wttr.in/?format=%l:+%c+%t+%h" 2>/dev/null)
	if [ -n "$RES" ]; then
		echo "$RES"
		exit 0
	fi
fi

echo "Info cuaca belum tersedia saat ini."
