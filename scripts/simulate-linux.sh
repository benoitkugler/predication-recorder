#!/usr/bin/env bash
# Simulation Linux complète avec le binaire Go final, sans console Qu-16.
# Nécessite snd-virmidi (amidi, aconnect), arecord et ffmpeg.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

SIM_DIR="$REPO_ROOT/simulation"
RECORDINGS_DIR="$SIM_DIR/recordings"
WORK_DIR="$SIM_DIR/work"
LOG_FILE="$SIM_DIR/recorder.log"
BINARY="$SIM_DIR/qu16-recorder"
AUDIO_DEVICE="${QU16_AUDIO_DEVICE:-default}"
SAMPLE_RATE="${QU16_SAMPLE_RATE:-16000}"
CAPTURE_SECONDS=2

PID=""
ACONNECT_FROM=""
ACONNECT_TO=""

require_cmd() {
  local path
  path="$(command -v "$1" 2>/dev/null)" || {
    echo "Erreur : '$1' est requis (installer alsa-utils et ffmpeg)." >&2
    exit 1
  }
  echo "  $1 : $path"
}

cleanup() {
  local status=$?
  if [[ -n "$PID" ]] && kill -0 "$PID" 2>/dev/null; then
    kill -TERM "$PID" 2>/dev/null || true
    wait "$PID" 2>/dev/null || true
  fi
  if [[ -n "$ACONNECT_FROM" ]]; then
    aconnect -d "$ACONNECT_FROM" "$ACONNECT_TO" 2>/dev/null || true
  fi
  exit "$status"
}
trap cleanup EXIT

echo "== 1/6 Vérification des outils =="
require_cmd go
require_cmd amidi
require_cmd aconnect
require_cmd arecord
require_cmd ffmpeg
echo "  Versions : go $(go version | awk '{print $3}'), \
$(amidi --version 2>/dev/null | head -n1), \
$(arecord --version 2>/dev/null | head -n1 | cut -d' ' -f1-3), \
$(ffmpeg -version 2>/dev/null | head -n1 | cut -d' ' -f1-3)"

echo "== 2/6 Détection des ports MIDI virtuels =="
mapfile -t MIDI_PORTS < <(amidi -l | awk '
  NR == 1 { next }
  $1 ~ /IO/ && tolower($0) ~ /virmidi|virtual raw midi/ { print $2 }
')
if (( ${#MIDI_PORTS[@]} < 2 )); then
  echo "Erreur : aucune paire de ports snd-virmidi trouvée dans 'amidi -l'." >&2
  echo "Charger le module avec : sudo modprobe snd-virmidi" >&2
  exit 1
fi
RX="${MIDI_PORTS[0]}"  # amidi -d (réception par le programme)
TX="${MIDI_PORTS[1]}"  # amidi -S (injection des messages)

# Un port snd-virmidi « hw:<carte>,<device> » correspond au client ALSA
# sequencer dont le nom se termine par « <carte>-<device> ».
seq_client_for() {
  local dev="$1" card num suffix line client name
  card="${dev#hw:}"
  card="${card%%,*}"
  num="${dev#*,}"
  num="${num%%,*}"
  num="${num#DEV=}"
  suffix="${card}-${num}"
  while IFS= read -r line; do
    if [[ "$line" =~ ^client[[:space:]]+([0-9]+):[[:space:]]+\'([^\']+)\' ]]; then
      client="${BASH_REMATCH[1]}"
      name="${BASH_REMATCH[2],,}"
      if [[ "$name" =~ (virmidi|virtual\ raw\ midi) && "$name" == *"$suffix" ]]; then
        echo "${client}:0"
        return 0
      fi
    fi
  done < <(aconnect -l)
  return 1
}

TX_CLIENT="$(seq_client_for "$TX")" || {
  echo "Erreur : client ALSA sequencer introuvable pour $TX" >&2
  exit 1
}
RX_CLIENT="$(seq_client_for "$RX")" || {
  echo "Erreur : client ALSA sequencer introuvable pour $RX" >&2
  exit 1
}
aconnect "$TX_CLIENT" "$RX_CLIENT"
ACONNECT_FROM="$TX_CLIENT"
ACONNECT_TO="$RX_CLIENT"
echo "  Boucle MIDI : $TX ($TX_CLIENT) -> $RX ($RX_CLIENT)"

echo "== 3/6 Vérification du périphérique audio =="
if ! arecord -q -D "$AUDIO_DEVICE" -f S24_3LE -r "$SAMPLE_RATE" -c 2 \
  --dump-hw-params -d 1 >/dev/null 2>&1; then
  echo "Erreur : périphérique ALSA '$AUDIO_DEVICE' inutilisable." >&2
  echo "Définir QU16_AUDIO_DEVICE (ex. default, plughw:CARD=PCH,DEV=0)." >&2
  exit 1
fi
echo "  Capture : $AUDIO_DEVICE, S24_3LE, ${SAMPLE_RATE} Hz, 2 canaux"

echo "== 4/6 Compilation et démarrage du binaire final =="
mkdir -p "$RECORDINGS_DIR" "$WORK_DIR"
rm -f "$RECORDINGS_DIR"/*.mp3 "$WORK_DIR"/*.wav "$LOG_FILE"
go build -o "$BINARY" ./cmd/qu16-recorder
echo "  Binaire : $BINARY"

QU16_MIDI_DEVICE="$RX" \
QU16_AUDIO_DEVICE="$AUDIO_DEVICE" \
QU16_RECORDINGS_DIR="$RECORDINGS_DIR" \
QU16_WORK_DIR="$WORK_DIR" \
QU16_SAMPLE_RATE="$SAMPLE_RATE" \
  "$BINARY" >"$LOG_FILE" 2>&1 &
PID=$!

wait_for_log() {
  local pattern="$1" attempts="${2:-100}"
  for ((i = 0; i < attempts; i++)); do
    if grep -qE "$pattern" "$LOG_FILE"; then
      return 0
    fi
    if ! kill -0 "$PID" 2>/dev/null; then
      echo "Erreur : le programme s'est arrêté prématurément :" >&2
      cat "$LOG_FILE" >&2
      return 1
    fi
    sleep 0.1
  done
  echo "Erreur : délai dépassé en attendant « $pattern » dans $LOG_FILE" >&2
  return 1
}

wait_for_log "En attente des commandes Mute/Unmute" 50

echo "== 5/6 Injection des séquences Unmute / Mute =="
START_MS="$(date +%s%3N)"
amidi -p "$TX" -S "90 20 3F 90 20 00"

WAV_READY=0
for ((i = 0; i < 100; i++)); do
  WAV_LINE="$(find "$WORK_DIR" -maxdepth 1 -name '*.wav' -printf '%s %p\n' 2>/dev/null | sort -nr | head -n1)"
  if [[ -n "$WAV_LINE" ]] && (( ${WAV_LINE%% *} > 10000 )); then
    WAV_READY=1
    break
  fi
  wait_for_log "Unmute détecté" 5 || true
  sleep 0.1
done
if (( WAV_READY == 0 )); then
  echo "Erreur : aucun WAV en cours d'enregistrement dans $WORK_DIR" >&2
  cat "$LOG_FILE" >&2
  exit 1
fi
echo "  Enregistrement actif : ${WAV_LINE#* }"

sleep "$CAPTURE_SECONDS"
amidi -p "$TX" -S "90 20 7F 90 20 00"
END_MS="$(date +%s%3N)"
WALL_DURATION="$(awk -v start="$START_MS" -v end="$END_MS" 'BEGIN { printf "%.2f", (end - start) / 1000 }')"
echo "  Durée Unmute → Mute : ${WALL_DURATION} s (attente configurée : ${CAPTURE_SECONDS} s)"

MP3=""
for ((i = 0; i < 150; i++)); do
  WAV_COUNT="$(find "$WORK_DIR" -maxdepth 1 -name '*.wav' | wc -l)"
  mapfile -t MP3S < <(find "$RECORDINGS_DIR" -maxdepth 1 -name '*.mp3')
  if (( WAV_COUNT == 0 && ${#MP3S[@]} == 1 )); then
    MP3="${MP3S[0]}"
    break
  fi
  if ! kill -0 "$PID" 2>/dev/null; then
    echo "Erreur : le programme s'est arrêté avant la fin du traitement :" >&2
    cat "$LOG_FILE" >&2
    exit 1
  fi
  sleep 0.1
done
if [[ -z "$MP3" ]]; then
  echo "Erreur : aucun MP3 finalisé ou WAV résiduel dans $WORK_DIR" >&2
  cat "$LOG_FILE" >&2
  exit 1
fi

echo "== 6/6 Vérifications et arrêt propre =="
[[ -s "$MP3" ]] || { echo "Erreur : MP3 vide : $MP3" >&2; exit 1; }
ffmpeg -hide_banner -loglevel error -nostdin -i "$MP3" -f null -
grep -q "noop" "$LOG_FILE" || { echo "Erreur : journalisation noop absente" >&2; exit 1; }
grep -qF "$MP3" "$LOG_FILE" || { echo "Erreur : chemin MP3 absent du journal" >&2; exit 1; }
if grep -qiE "erreur|error|fatal" "$LOG_FILE"; then
  echo "Erreur : le journal contient une erreur :" >&2
  cat "$LOG_FILE" >&2
  exit 1
fi

kill -TERM "$PID"
wait "$PID"
EXIT_CODE=$?
PID=""
if (( EXIT_CODE != 0 )); then
  echo "Erreur : arrêt du binaire avec le statut $EXIT_CODE" >&2
  cat "$LOG_FILE" >&2
  exit 1
fi

MP3_DURATION=""
if command -v ffprobe >/dev/null 2>&1; then
  MP3_DURATION="$(ffprobe -v error -show_entries format=duration -of default=nw=1:nk=1 "$MP3" 2>/dev/null || true)"
fi

echo ""
echo "Simulation réussie."
echo "  Durée (Unmute → Mute) : ${WALL_DURATION} s"
if [[ -n "$MP3_DURATION" ]]; then
  echo "  Durée du MP3          : ${MP3_DURATION} s"
fi
echo "  MP3    : $MP3"
echo "  Journal: $LOG_FILE"
echo "  Binaire: $BINARY"
