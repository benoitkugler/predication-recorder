# Plan de réalisation — Qu-16 Automated Audio Recorder

## 1. Objet et contexte

Ce document définit la conception, les étapes de réalisation et la documentation du
logiciel **Qu-16 Automated Audio Recorder**. Le logiciel doit fonctionner sur un
Raspberry Pi sous Raspberry Pi OS/Linux et enregistrer automatiquement un mix ou
un canal de la console Allen & Heath Qu-16 lorsque son bouton Mute est ouvert.

Le dépôt contient le présent plan et une implémentation Go portable initiale. Le
brouillon Go fourni dans la demande a servi de point de départ, mais ses points
critiques ont été corrigés dans cette base.

### Périmètre fonctionnel

- Écouter en continu les messages MIDI USB de la Qu-16 avec `amidi`.
- Reconnaître les messages MIDI configurés pour Unmute et Mute d'une tranche
  ou d'un mix prédéfini.
- Démarrer `arecord` à Unmute et finaliser le WAV avec `SIGINT` à Mute.
- Capturer en stéréo, 48 kHz, 24 bits, sur les canaux USB 1 et 2 de la console.
- Convertir le WAV en MP3 avec `ffmpeg`, puis supprimer le WAV après un encodage
  réussi.
- Traiter le MP3 avec un backend de transfert configurable, `noop` par défaut tant
  que la destination distante n'est pas définie.
- Ne pas bloquer l'écoute MIDI pendant la finalisation, l'encodage ou le traitement
  du transfert.
- Fournir un binaire Go unique avec sa configuration compilée et un service systemd.

## 2. Analyse du brouillon Go

Le brouillon reprend la bonne architecture générale (`amidi` → `arecord` → `ffmpeg` →
transfert), mais les points suivants doivent être traités :

1. **Analyse MIDI fragile.** La lecture par lignes et les recherches avec
   `strings.Contains` peuvent perdre un événement si plusieurs messages arrivent
   dans une même ligne, si un message est fractionné, ou si le buffer est vidé entre
   les deux tests. Il faut analyser un flux d'octets et reconnaître des messages
   complets, sans dépendre des sauts de ligne de `amidi`.
2. **Attente bloquante.** `recCmd.Wait()` dans la boucle MIDI retarde l'écoute
   pendant l'arrêt d'`arecord`. L'arrêt doit être suivi d'une finalisation
   asynchrone, avec un délai maximal et la gestion des erreurs de processus.
3. **Machine à états incomplète.** Les cas Unmute pendant un enregistrement, Mute
   sans enregistrement actif et enchaînement rapide Unmute/Mute doivent avoir des
   comportements explicites et testés.
4. **Cycle de vie des fichiers.** Les noms basés sur la seconde peuvent entrer en
   collision. Le répertoire `/tmp` n'est pas un emplacement de stockage durable par
   défaut. Le répertoire, le format des noms et la conservation des fichiers en cas
   d'erreur doivent être configurables.
5. **Traitement non borné des fichiers.** Une goroutine par fichier peut saturer le
   Raspberry Pi. Prévoir une file bornée et un worker unique, avec des nouvelles
   tentatives pour le transfert.
6. **Erreurs et arrêt du programme.** Il faut vérifier `scanner.Err()`, attendre et
   contrôler `amidi`, gérer les erreurs FFmpeg et `os.Remove`, et arrêter proprement
   les sous-processus sur SIGTERM/SIGINT.
7. **Configuration matériel.** Le périphérique ALSA, le canal MIDI, `CH`, les
   canaux USB et la destination de transfert ne doivent pas être codés en
   dur sans possibilité de configuration.
8. **Tests absents.** Le parseur, la machine à états et le traitement des fichiers
   doivent être couverts par des tests unitaires et par une simulation de bout en
   bout.

## 3. Architecture proposée

### Principes

- Go ne manipule pas directement les échantillons audio : ALSA/ALSA-utils effectue
  la capture et FFmpeg l'encodage.
- Le cœur du programme est une machine à états : `idle`, `recording`, `stopping`.
- Les commandes système sont encapsulées derrière de petites interfaces afin de
  pouvoir utiliser des faux exécutables dans les tests.
- La configuration initiale est un struct Go compilé dans le binaire ; aucune
  dépendance Go externe n'est nécessaire pour le socle.
- Tant que la destination distante n'est pas choisie, `upload.backend` vaut `noop` :
  le MP3 est conservé localement et aucun accès réseau n'est effectué.
- Les fichiers temporaires et les fichiers définitifs sont distingués par des
  chemins configurables.

### Structure du dépôt cible

```text
cmd/qu16-recorder/main.go          Point d'entrée et cycle de vie du service
internal/app/                     Configuration, orchestration, machine à états,
                                   gestion des processus et des signaux
internal/midi/                    Parseur du flux MIDI et reconnaissance MIDI
internal/pipeline/                Capture arecord, conversion FFmpeg, nettoyage,
                                   file bornée et transfert des fichiers
deploy/qu16-recorder.service      Unité systemd
internal/.../*_test.go            Tests unitaires
README.md                         Guide unique en français
PLAN.md                           Le présent plan
```

Trois packages internes suffisent pour cette application. Les responsabilités
restent séparées, sans sous-paquets supplémentaires nécessaires.

### Comportement attendu

1. Au démarrage, valider la configuration compilée, puis vérifier que les outils
   `amidi`, `arecord` et `ffmpeg` sont disponibles.
2. Ouvrir le port MIDI configuré et poursuivre l'écoute.
3. À Unmute valide, en état `idle`, créer un nom de fichier unique et lancer
   `arecord` avec les paramètres audio configurés.
4. À Mute valide, en état `recording`, envoyer `SIGINT` à `arecord`, attendre sa
   finalisation hors de la boucle MIDI, puis vérifier que le WAV est lisible.
5. Placer le WAV dans une file de traitement bornée. Un worker convertit le fichier
   en MP3 ; seul un encodage réussi autorise la suppression du WAV.
6. Avec le backend `noop` temporaire, journaliser que le transfert est désactivé et
   conserver le MP3 localement, sans contacter le réseau. Une fois la destination
   choisie, utiliser le backend réel avec des nouvelles tentatives et conserver le
   fichier local en cas d'échec.
7. Sur SIGTERM/SIGINT du service, cesser l'écoute, arrêter proprement la capture
   active et attendre les tâches essentielles avant la sortie.

## 4. Configuration compilée

La configuration initiale est un struct `app.Config` dans
`cmd/qu16-recorder/main.go`. Elle est compilée dans le binaire et ne nécessite aucun
fichier JSON. Les champs sont :

- `MIDI.Device` : par exemple `hw:CARD=Qu16,DEV=0` ;
- `MIDI.Channel` : canal MIDI Qu de 1 à 16 ;
- `MIDI.CH` : channel/input mixer de 0 à 127 ;
- `Audio.Device` : périphérique ALSA passé à `arecord -D` ;
- `Audio.Channels` : option `-c`/`--channels` (1 mono, 2 stéréo), ici USB 1/2 ;
- `Audio.SampleRate` : option `-r`/`--rate` en Hz, ici `16000` ;
- `Audio.SampleFormat` : option `-f`/`--format`, ici `S24_3LE` ;
- `Storage.RecordingsDir` : répertoire local persistant ;
- `Storage.WorkDir` : répertoire des fichiers en cours de traitement ;
- `Upload.Backend` : `noop` dans la configuration initiale ;
- `Processing.QueueSize` : capacité de la file bornée de WAV en attente, ici `4` ;
- `Processing.StopTimeout` : délai maximal en secondes avant de tuer `arecord`, ici `5`.

Les séquences canoniques sont générées depuis `MIDI.Channel` et `MIDI.CH` selon la
section « Mute control » de Qu MIDI Protocol V1.9 :

- `N = MIDI.Channel - 1` et status NOTE ON = `0x90 | N` ;
- pour les inputs, `CH = 0x20 + (input - 1)` ;
- Unmute / Mute off : vélocité `0x3F` ; Mute / Mute on : vélocité `0x7F`.

Source : https://www.allen-heath.com/content/uploads/2023/06/Qu_MIDI_Protocol_V1.9.pdf

Une unité systemd pourra fournir des surcharges plus tard. Les valeurs seront validées
au démarrage avec des messages d'erreur actionnables.

## 5. Étapes de réalisation

### Étape 0 — Socle portable sur macOS

Constat sur la machine de développement : Go 1.24.4 est disponible. `amidi` et
`arecord` sont absents. `ffmpeg` est présent, mais son exécution échoue actuellement
à cause d'une bibliothèque macOS manquante (`libtiff.5.dylib`) ; il ne sera pas utilisé
pour les tests initiaux.

- Initialiser le module Go avec une version compatible avec Raspberry Pi OS.
- Implémenter la configuration, le parseur MIDI, la machine à états et les interfaces
  de processus avec du Go portable, sans dépendance à ALSA.
- Utiliser des faux exécutables et des répertoires temporaires pour tester le cycle
  de vie sans `amidi`, `arecord` ou FFmpeg.
- Exécuter `go test ./...` sur macOS pour les tests unitaires portables.
- Isoler les tests ALSA/MIDI dans des tests d'intégration avec le tag de build
  `linux && integration`, afin qu'ils ne soient pas exécutés sur macOS.
- Vérifier la compilation croisée Linux ARM64/ARMv7 depuis macOS sans exécuter les
  binaires Linux sur la machine de développement.
- Ne pas installer de dépendances ni modifier la configuration système sans accord.

### Étape 1 — Validation matérielle et MIDI

- Identifier les cartes avec `arecord -l` et `amidi -l`.
- Vérifier les paramètres du périphérique avec `arecord --dump-hw-params`.
- Capturer les messages réellement envoyés par la Qu-16 pour la tranche cible.
- Confirmer le canal MIDI, `CH` et le routage USB 1/2 avant de figer les valeurs
  de la configuration.

### Étape 2 — Socle du projet

- Ajouter le point d'entrée et finaliser la configuration, les interfaces et la
  journalisation.
- Ajouter `.gitignore` et les commandes de build.

### Étape 3 — MIDI et machine à états

- Implémenter un parseur de flux d'octets tolérant aux messages fractionnés ou
  groupés.
- Filtrer le canal MIDI et le `CH` configurés.
- Implémenter les transitions `idle`, `recording` et `stopping`.
- Écrire des tests pour les messages incomplets, groupés, dupliqués, sur un autre
  canal et les transitions rapides.

### Étape 4 — Capture audio

- Implémenter le lancement d'`arecord`, l'arrêt par SIGINT et l'attestation de la
  finalisation du WAV.
- Éviter toute attente bloquante dans la boucle MIDI.
- Gérer les erreurs de démarrage, de signal, d'attente et de fichier.
- Tester avec de faux exécutables avant les tests matériels.

### Étape 5 — MP3 et transfert

- Implémenter la conversion FFmpeg avec des options non interactives.
- Supprimer le WAV uniquement après une conversion réussie.
- Implémenter d'abord l'interface de transfert et le backend `noop`, valeur par
  défaut : journalisation du mode sans transfert, aucun accès réseau et conservation
  du MP3 local.
- Ajouter la file bornée, le worker unique et la journalisation. Les nouvelles tentatives
  seront activées avec un backend réel.
- Tester les cas de succès, d'échec FFmpeg et de conservation du MP3 en mode `noop`.
- Implémenter ensuite le backend choisi (`rclone`, HTTP/API ou SFTP) et tester les
  échecs réseau et la reprise une fois la destination définie.

### Étape 6 — Simulation Linux sans console

- Configurer une source ALSA de simulation et le module `snd-virmidi`.
- Injecter les séquences Unmute/Mute avec `amidi` depuis un second terminal.
- Vérifier la création du WAV, sa finalisation, la conversion MP3, le nettoyage,
  la journalisation du mode `noop` et la conservation du MP3 local.
- Automatiser ce scénario dans les tests d'intégration lorsque les outils sont
  disponibles.

### Étape 7 — Validation avec la Qu-16

- Contrôler le routage **Setup > I/O Patch > USB Audio** vers les canaux USB 1 et 2.
- Exécuter un cycle complet avec la tranche réelle.
- Vérifier le format WAV, la durée, l'absence de corruption, le MP3, le mode `noop`
  et la conservation du fichier local.
- Tester les ouvertures/fermetures rapides et l'arrêt du service pendant un
  enregistrement.

### Étape 8 — Compilation et déploiement

- Produire les binaires Linux ARM64 et ARMv7 selon l'architecture de Raspberry Pi OS.
- Installer les dépendances `alsa-utils` et `ffmpeg`.
- Fournir une unité systemd avec redémarrage automatique et dépendances adaptées.
- Documenter les permissions ALSA/MIDI, le stockage local et le réseau.

## 6. Documentation à produire

### `README.md` — guide unique

Un seul fichier `README.md`, en français, doit couvrir l'ensemble de la documentation :

- présentation, fonctionnalités et architecture ;
- prérequis matériels et logiciels, installation et configuration ;
- messages Note On, canal MIDI et `CH` ;
- routage USB 1/2, format audio et vérifications ALSA ;
- utilisation, simulation avec ALSA/`snd-virmidi` et validation avec la Qu-16 ;
- développement sur macOS, tests unitaires et compilation croisée Linux ;
- compilation ARM64/ARMv7, installation et service systemd ;
- journalisation, conservation des fichiers, mode `noop` temporaire et dépannage.

## 7. Points à confirmer avant le déploiement matériel

- Destination du transfert : encore à définir (`rclone`, HTTP/API ou SFTP). En
  attendant, utiliser le backend `noop` et conserver les MP3 localement.
- Tranche ou mix à enregistrer, canal MIDI et `CH` exacts.
- Répertoire local de stockage, capacité de rétention et comportement en cas de
  saturation du disque.
- Politique pour Unmute pendant un enregistrement et pour les ouvertures/fermetures
  très rapprochées.
- Modèle de Raspberry Pi et architecture de Raspberry Pi OS à cibler en priorité.

## 8. Critères de finition

- Sur macOS, `go test ./...` valide les tests unitaires portables du parseur MIDI, de
  la machine à états et du traitement des fichiers ; les tests d'intégration Linux
  sont exclus par leur tag de build.
- Le scénario simulé complet crée un WAV valide, le convertit en MP3, nettoie le WAV
  après succès et conserve le MP3 avec le backend `noop`.
- Le scénario avec la Qu-16 valide le démarrage et l'arrêt automatiques ainsi que le
  routage stéréo USB 1/2.
- L'encodage et le transfert ne bloquent pas la détection des événements MIDI.
- Les binaires ARM64 et ARMv7 se compilent et le service systemd est documenté.
- La documentation permet une installation, une simulation et un déploiement sans
  connaissance du code source.

## 9. Calcul des séquences MIDI depuis la configuration

**Statut : implémenté.**

### Configuration

`app.MIDIConfig` utilise deux valeurs haut niveau :

- `Channel` : canal MIDI Qu de 1 à 16 ; `N = Channel - 1` ;
- `CH` : octet du channel/input mixer de 0 à 127. Input 1 = `0x20`, Input 2 =
  `0x21`, Mix 1 = `0x60`.

Les anciens champs hexadécimaux `Unmute` et `Mute` ont été retirés pour éviter deux
sources de vérité. La configuration reste un struct Go compilé dans le binaire.

### Génération et décodage

`internal/midi` fournit :

- `NoteOnOffSequence` pour construire une séquence NOTE ON suivie de NOTE OFF en
  `[6]byte` ;
- `MuteSequences` pour obtenir les séquences canoniques Unmute et Mute en `[6]byte` ;
- `NewNoteDecoder` pour décoder les événements réellement lus.

Le générateur utilise `status = 0x90 | (Channel - 1)`, les vélocités canoniques
`0x3F` (Unmute) et `0x7F` (Mute), puis un NOTE OFF à vélocité `0x00`.

Le décodeur Note On ignore NOTE OFF et la vélocité `00`, classe les vélocités
`01–3F` comme Unmute et `40–7F` comme Mute, et filtre sur le canal MIDI et le `CH`
configurés. Il gère les messages fractionnés, coalescés et le running status.
L'application utilise ce décodeur ; le générateur reste utile pour la documentation
et les tests.

### Tests et documentation

- Tests table-driven pour Input 1, Input 2, Mix 1, plusieurs canaux MIDI et les
  valeurs invalides.
- Tests des messages fractionnés/coalescés, NOTE OFF ignoré, running status et
  limites de vélocité `01`, `3F`, `40`, `7F`.
- `README.md` documente les formules, les exemples, le PDF et la distinction Qu `N`
  / DAW `N+1`.
- Une future unité systemd pourra fournir `Channel` et `CH` comme surcharges.

### Critères d'acceptation

- Changer uniquement `MIDI.Channel` et `MIDI.CH` suffit à cibler une autre entrée
  ou un autre mix.
- Les séquences générées correspondent aux exemples du PDF.
- Les tests unitaires macOS passent sans ALSA ni console.
- La documentation ne présente plus les séquences hexadécimales comme une donnée à
  modifier manuellement.
