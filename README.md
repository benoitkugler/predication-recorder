# Qu-16 Automated Audio Recorder

Enregistreur audio autonome pour une console Allen & Heath Qu-16 connectée à un
Raspberry Pi sous Linux. Le programme écoute les événements MIDI, capture le mix
stéréo avec ALSA, convertit les WAV en MP3 avec FFmpeg et conserve les fichiers
localement tant que la destination distante n'est pas configurée.

> **État actuel :** la base Go portable, ses tests unitaires et des tests
> d'intégration Linux utilisant les vraies commandes `amidi`, `arecord` et
> `ffmpeg` sont implémentés. La simulation `snd-virmidi`, la validation avec la
> console et le service systemd restent à valider sur Linux/Raspberry Pi.

## Architecture

Le binaire Go ne gère pas les échantillons audio directement. Il orchestre les
outils Linux natifs :

1. `amidi` fournit le flux MIDI de la Qu-16 ;
2. `arecord` capture le WAV stéréo 16 kHz / 24 bits ;
3. `SIGINT` finalise proprement le WAV à Mute ;
4. FFmpeg convertit le WAV en MP3 ;
5. le backend `noop` journalise le MP3 et le conserve localement, sans accès réseau.

La structure interne est volontairement limitée à trois packages :

- `internal/app` : configuration, orchestration et machine à états ;
- `internal/midi` : décodage du flux `amidi` et reconnaissance des séquences ;
- `internal/pipeline` : sous-processus, file de traitement, FFmpeg et `noop`.

## Prérequis

### Pour développer et tester sur macOS

- Go 1.22 ou plus récent.
- Aucun outil ALSA n'est nécessaire pour les tests unitaires : les sous-processus
  sont remplacés par des faux dans les tests.

Vérifications :

```sh
go test ./...
go test -race ./...
go vet ./...
```

Le `ffmpeg` installé sur une machine macOS n'est pas nécessaire pour ces tests.
Les tests `*_linux_test.go` ne sont pas compilés sur macOS.

### Pour utiliser sur Raspberry Pi OS/Linux

- Raspberry Pi OS Lite, de préférence en 64 bits sur un Pi 4/5 ;
- `alsa-utils` (`amidi` et `arecord`) ;
- `ffmpeg` avec l'encodeur `libmp3lame` ;
- Go uniquement sur la machine de compilation, pas nécessairement sur le Pi.

Sur Debian/Ubuntu/Raspberry Pi OS :

```sh
sudo apt update
sudo apt install alsa-utils ffmpeg
arecord -l
amidi -l
```

### Tests d'intégration Linux

Sur Linux, `go test ./...` exécute également des tests utilisant les vraies
commandes système :

- `arecord` capture réellement quelques centaines de millisecondes ; le WAV est
  vérifié (en-tête RIFF/WAVE, PCM 24 bits, stéréo, données non vides) ;
- `ffmpeg` convertit un WAV en MP3, le MP3 est décodé pour vérification, le WAV
  est supprimé après succès et conservé en cas d'échec ; le backend `noop` est
  vérifié ;
- `amidi` et le scénario complet Unmute/Mute utilisent une paire de ports MIDI
  virtuels `snd-virmidi` ; ces tests sont ignorés (`SKIP`) si aucun port n'est
  disponible. Le test configure automatiquement la boucle ALSA sequencer avec
  `aconnect` entre les deux ports virtuels, puis la supprime à la fin.

Pour activer les tests MIDI sans console Qu-16 :

```sh
sudo modprobe snd-virmidi
amidi -l
go test -v ./...
```

Selon le noyau, `amidi -l` nomme ces ports `VirMIDI` ou `Virtual Raw MIDI` ;
les deux formes sont reconnues automatiquement.

Variables d'environnement facultatives :

| Variable                 | Rôle                                   | Valeur par défaut          |
| ------------------------ | -------------------------------------- | -------------------------- |
| `QU16_TEST_AUDIO_DEVICE` | Périphérique ALSA passé à `arecord -D` | `default`                  |
| `QU16_TEST_MIDI_INPUT`   | Port `amidi -p ... -d` (réception)     | 1er port `VirMIDI` détecté |
| `QU16_TEST_MIDI_OUTPUT`  | Port `amidi -p ... -S` (injection)     | 2e port `VirMIDI` détecté  |

Si un outil ou un périphérique est absent, le test concerné est ignoré avec un
message explicite. Aucun test ne modifie la configuration système et tous les
fichiers créés sont placés dans des répertoires temporaires.

### Simulation complète avec le binaire final

Le script `scripts/simulate-linux.sh` exécute un cycle réel avec le binaire Go
compilé, sans console Qu-16 : il détecte une paire de ports `snd-virmidi`,
configure la boucle avec `aconnect`, compile `./cmd/qu16-recorder`, injecte les
séquences Unmute (`90 20 3F 90 20 00`) puis Mute (`90 20 7F 90 20 00`), et
vérifie la chaîne complète `amidi` → `arecord` → WAV → `ffmpeg` → MP3 → `noop`,
puis l'arrêt propre par `SIGTERM`.

```sh
sudo modprobe snd-virmidi   # si ce n'est pas déjà fait
./scripts/simulate-linux.sh
```

Le script affiche la durée écoulée entre l'injection d'Unmute et celle de Mute,
puis la durée du MP3 produit (via `ffprobe`, si disponible), ce qui permet de
vérifier que l'enregistrement correspond bien à la fenêtre de capture.

Les artefacts sont conservés dans `./simulation/` (ignoré par Git) :
`qu16-recorder`, `recorder.log`, `work/` et `recordings/`. Le périphérique
d'enregistrement peut être choisi avec `QU16_AUDIO_DEVICE` (par défaut
`default`), la fréquence avec `QU16_SAMPLE_RATE` (par défaut `16000`). Le binaire est
recompilé à chaque exécution du script.

## Configuration compilée

La configuration initiale est un struct `app.Config` dans
`cmd/qu16-recorder/main.go`. Ses valeurs sont compilées dans le binaire ; aucun
fichier de configuration JSON n'est lu au démarrage. Des surcharges ponctuelles
sont possibles par variables d'environnement (`QU16_MIDI_DEVICE`,
`QU16_AUDIO_DEVICE`, `QU16_RECORDINGS_DIR`, `QU16_WORK_DIR`,
`QU16_SAMPLE_RATE`), notamment pour la simulation ; elles sont validées de la
même manière que la configuration compilée.

Champs principaux :

- `MIDI.Device` : port ALSA MIDI, par exemple `hw:CARD=Qu16,DEV=0` ;
- `MIDI.Channel` : canal MIDI Qu sur une base de 1 à 16 ;
- `MIDI.CH` : channel/input mixer de 0 à 127 (`0x20` = Input 1, `0x21` = Input 2,
  `0x60` = Mix 1) ;
- `Audio.Device` : périphérique ALSA passé à `arecord -D` ;
- `Storage.WorkDir` : WAV temporaires ;
- `Storage.RecordingsDir` : MP3 finaux conservés localement ;
- `Upload.Backend` : `noop` pour le fonctionnement actuel ;
- `Processing` : file bornée et délai d'arrêt d'`arecord` ; un worker unique est utilisé.

### Audio (`arecord`)

| Option | Nom complet  | Rôle                                                                  | Valeurs courantes                                                                                                                    |
| ------ | ------------ | --------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| `-f`   | `--format`   | Définit le format d'échantillonnage (encodage et profondeur de bits). | `cd` (16 bits, 44.1 kHz, stéréo), `dat` (16 bits, 48 kHz, stéréo), `S16_LE` (16 bits signé, Little Endian), `U8` (8 bits non signé). |
| `-r`   | `--rate`     | Définit la fréquence d'échantillonnage en Hertz (Hz).                 | `8000` (téléphonie), `16000` (voix), `44100` (qualité CD), `48000` (vidéo/DAT).                                                      |
| `-c`   | `--channels` | Définit le nombre de canaux audio.                                    | `1` (mono), `2` (stéréo).                                                                                                            |

La configuration actuelle utilise `Audio.SampleFormat = "S24_3LE"` (24 bits signé,
little endian), `Audio.SampleRate = 16000` et `Audio.Channels = 2`.

### Processing

| Champ                    | Rôle                                                                                                                                                      | Valeur initiale | Validation            |
| ------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------: | --------------------- |
| `Processing.QueueSize`   | Capacité de la file bornée contenant les chemins WAV en attente de traitement. Une file pleine bloque l’ajout jusqu’à ce qu’un worker libère de la place. |             `4` | Strictement positive. |
| `Processing.StopTimeout` | Délai maximal en secondes pour attendre `arecord` après `SIGINT` avant de le tuer.                                                                        |             `5` | Strictement positif.  |

`QueueSize` est transmis au `pipeline.Processor`, qui utilise un worker unique.
`StopTimeout` est utilisé pendant la finalisation de l’enregistrement.

Les séquences canoniques sont calculées à partir de `MIDI.Channel` et `MIDI.CH`
selon la section « Mute control » du document
[Qu MIDI Protocol V1.9](https://www.allen-heath.com/content/uploads/2023/06/Qu_MIDI_Protocol_V1.9.pdf) :

- `N = MIDI.Channel - 1` et status NOTE ON = `0x90 | N` ;
- pour les inputs, `CH = 0x20 + (input - 1)` ;
- Unmute / Mute off utilise la vélocité `0x3F`, Mute / Mute on utilise `0x7F` ;
- chaque séquence canonique est suivie d'un NOTE OFF avec vélocité `0x00`.

Exemples générés :

| Cible   | Channel |     CH | Unmute              | Mute                |
| ------- | ------: | -----: | ------------------- | ------------------- |
| Input 1 |       1 | `0x20` | `90 20 3F 90 20 00` | `90 20 7F 90 20 00` |
| Input 2 |       1 | `0x21` | `90 21 3F 90 21 00` | `90 21 7F 90 21 00` |
| Mix 1   |       1 | `0x60` | `90 60 3F 90 60 00` | `90 60 7F 90 60 00` |

L'application utilise un décodeur Note On qui ignore NOTE OFF et la vélocité `00`,
puis classe les vélocités `01–3F` comme Unmute et `40–7F` comme Mute. Il filtre aussi
sur le canal MIDI et le `CH` configurés, et accepte les messages fractionnés,
coalescés ou avec running status. Les fonctions `midi.MuteSequences` et
`midi.NoteOnOffSequence` fournissent les séquences canoniques sous forme de `[6]byte`
pour la documentation et les tests.

Les fonctions Qu utilisent le canal `N` ; les strips DAW utilisent `N+1`. Ne pas
confondre ces deux espaces de messages. Vérifier les messages réellement envoyés avec
`amidi -d` avant le déploiement.

Une unité systemd pourra fournir des surcharges de configuration plus tard. L'interface
de ces surcharges sera définie avec le déploiement, sans réintroduire de fichier JSON.

## Compilation et exécution

Sur la machine de développement :

```sh
go build -o qu16-recorder ./cmd/qu16-recorder
./qu16-recorder
```

Sur macOS, l'exécution réelle attendra un message d'erreur si `amidi` ou `arecord`
est absent ; c'est normal. Les tests unitaires ne dépendent pas de ces exécutables.

Compilation croisée Linux depuis macOS :

```sh
GOOS=linux GOARCH=arm64 go build -o qu16-recorder-arm64 ./cmd/qu16-recorder
GOOS=linux GOARCH=arm GOARM=7 go build -o qu16-recorder-armv7 ./cmd/qu16-recorder
```

Choisir `arm64` pour un OS `aarch64`, ou `arm` avec `GOARM=7` pour un OS `armv7l`.

## Routage Qu-16 et validation Linux

Dans la console, assigner le mix ou la tranche à enregistrer aux canaux USB 1 et 2 :

```text
Setup > I/O Patch > USB Audio
```

Sur Linux, avant le premier enregistrement :

1. vérifier `arecord -l` et `amidi -l` ;
2. adapter `CARD=Qu16`, le port MIDI, `MIDI.Channel` et `MIDI.CH` ;
3. lancer le programme compilé avec `./qu16-recorder` ;
4. ouvrir puis fermer le Mute de la tranche cible ;
5. vérifier le WAV finalisé, le MP3 produit et sa conservation avec `noop`.

La simulation sans console utilisera ALSA et le module `snd-virmidi` dans une étape
Linux ultérieure. Elle n'est pas exécutée sur macOS.

## Comportement en cas d'erreur

- Un échec de démarrage d'`arecord` ne fait pas démarrer de traitement.
- Un échec FFmpeg conserve le WAV pour diagnostic et ne supprime pas le fichier.
- Le WAV n'est supprimé qu'après une conversion MP3 réussie.
- En mode `noop`, aucun réseau n'est contacté et le MP3 final reste dans
  `storage.recordings_dir`.
- À l'arrêt du service, la capture active est interrompue et les fichiers en file
  sont traités avant la sortie.

## Points encore à configurer

La destination finale du MP3 reste à choisir (`rclone`, HTTP/API ou SFTP). Le backend
réel, les identifiants, la rétention disque et le service systemd seront ajoutés
lorsque ces choix seront disponibles.
