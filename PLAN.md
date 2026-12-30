# Plan de réalisation — Qu-16 Automated Audio Recorder

## 1. Objet et état actuel

Le logiciel **Qu-16 Automated Audio Recorder** doit tourner sur un Raspberry Pi
sous Raspberry Pi OS/Linux et enregistrer automatiquement un mix ou une tranche
de la console Allen & Heath Qu-16 lorsque son bouton Mute est ouvert : écoute
MIDI avec `amidi`, capture stéréo 16 kHz / 24 bits sur les canaux USB 1 et 2 avec
`arecord`, finalisation du WAV par `SIGINT`, conversion MP3 avec `ffmpeg`, puis
transfert (backend `noop` tant que la destination n'est pas choisie).

L'implémentation Go, le décodage MIDI, la machine à états, les tests unitaires et
d'intégration Linux utilisant les vraies commandes (`go test ./...`) ainsi que la
simulation complète sans console (`scripts/simulate-linux.sh`) sont en place et
validés. La configuration, l'architecture, l'utilisation et le dépannage sont
documentés dans `README.md`, qui reste le guide unique.

## 2. Prochaines étapes

### Validation matérielle et MIDI

- Identifier les cartes avec `arecord -l` et `amidi -l`.
- Vérifier les paramètres du périphérique avec `arecord --dump-hw-params`.
- Capturer les messages réellement envoyés par la Qu-16 pour la tranche cible et
  confirmer `MIDI.Channel`, `MIDI.CH` et le routage USB 1/2.

### Validation avec la Qu-16

- Contrôler le routage **Setup > I/O Patch > USB Audio** vers les canaux USB 1 et 2.
- Exécuter un cycle complet avec la tranche réelle (Unmute puis Mute).
- Vérifier le format WAV, la durée, l'absence de corruption, le MP3 produit, la
  journalisation de la conversion et du mode `noop`, et la conservation du fichier.
- Tester les ouvertures/fermetures rapides et l'arrêt du service pendant un
  enregistrement.

### Backend de transfert et rétention

- Choisir la destination du MP3 (`rclone`, HTTP/API ou SFTP) et remplacer le
  backend `noop` par une implémentation avec nouvelles tentatives, en conservant
  le fichier local en cas d'échec.
- Définir le répertoire de stockage persistant, la capacité de rétention et le
  comportement en cas de saturation du disque.

### Unité systemd et déploiement

- Fournir `deploy/qu16-recorder.service` : redémarrage automatique, dépendances
  ALSA/réseau adaptées, `Environment=` pour les surcharges `QU16_*`, permissions
  ALSA/MIDI et accès au stockage local.
- Produire les binaires Linux ARM64 (`GOARCH=arm64`) et ARMv7 (`GOARCH=arm`,
  `GOARM=7`) selon l'architecture de Raspberry Pi OS.
- Installer `alsa-utils` et `ffmpeg` sur le Pi, déployer le binaire et activer le
  service.

## 3. Points à confirmer avant le déploiement matériel

- Destination du transfert (`rclone`, HTTP/API ou SFTP) et identifiants associés.
- Tranche ou mix à enregistrer, canal MIDI et `CH` exacts.
- Répertoire local, rétention et politique en cas de disque plein.
- Politique pour Unmute pendant un enregistrement et les ouvertures/fermetures
  très rapprochées.
- Modèle de Raspberry Pi et architecture de Raspberry Pi OS à cibler en priorité.

## 4. Critères de finition

- Un cycle complet avec la Qu-16 valide le démarrage et l'arrêt automatiques ainsi
  que le routage stéréo USB 1/2.
- L'encodage et le transfert ne bloquent pas la détection des événements MIDI.
- Le backend réel est implémenté avec reprises et conservation locale en cas
  d'échec.
- Les binaires ARM64 et ARMv7 se compilent et le service systemd démarre
  automatiquement sur le Pi.
- `README.md` couvre l'installation, la simulation et le déploiement sans
  connaissance du code source.
