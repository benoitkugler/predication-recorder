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
- Reconnaître les séquences NRPN configurées pour Unmute et Mute d'une tranche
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
   Raspberry Pi. Prévoir une file bornée et un ou plusieurs workers, avec des
   nouvelles tentatives pour le transfert.
6. **Erreurs et arrêt du programme.** Il faut vérifier `scanner.Err()`, attendre et
   contrôler `amidi`, gérer les erreurs FFmpeg et `os.Remove`, et arrêter proprement
   les sous-processus sur SIGTERM/SIGINT.
7. **Configuration matériel.** Le périphérique ALSA, le canal MIDI, les séquences
   NRPN, les canaux USB et la destination de transfert ne doivent pas être codés en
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
internal/midi/                    Parseur du flux MIDI et reconnaissance NRPN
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
- `MIDI.Channel` : canal MIDI de la tranche ;
- `MIDI.Unmute` et `MIDI.Mute` : séquences NRPN complètes ;
- `Audio.Device` et `Audio.Channels` : périphérique ALSA et canaux USB 1/2 ;
- `Audio.SampleRate` : `48000` ;
- `Audio.SampleFormat` : `S24_3LE` ;
- `Storage.RecordingsDir` : répertoire local persistant ;
- `Storage.WorkDir` : répertoire des fichiers en cours de traitement ;
- `Upload.Backend` : `noop` dans la configuration initiale ;
- `Processing` : workers, file et délai d'arrêt.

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

### Étape 1 — Validation matérielle et NRPN

- Identifier les cartes avec `arecord -l` et `amidi -l`.
- Vérifier les paramètres du périphérique avec `arecord --dump-hw-params`.
- Capturer les messages réellement envoyés par la Qu-16 pour la tranche cible.
- Confirmer les séquences NRPN, le canal MIDI et le routage USB 1/2 avant de figer
  les valeurs par défaut.

### Étape 2 — Socle du projet

- Ajouter le point d'entrée et finaliser la configuration, les interfaces et la
  journalisation.
- Ajouter `.gitignore` et les commandes de build.

### Étape 3 — MIDI et machine à états

- Implémenter un parseur de flux d'octets tolérant aux messages fractionnés ou
  groupés.
- Filtrer le canal et les messages NRPN configurés.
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
- Ajouter la file bornée, les workers et la journalisation. Les nouvelles tentatives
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
- messages NRPN, canal MIDI et séquences Unmute/Mute ;
- routage USB 1/2, format audio et vérifications ALSA ;
- utilisation, simulation avec ALSA/`snd-virmidi` et validation avec la Qu-16 ;
- développement sur macOS, tests unitaires et compilation croisée Linux ;
- compilation ARM64/ARMv7, installation et service systemd ;
- journalisation, conservation des fichiers, mode `noop` temporaire et dépannage.

## 7. Points à confirmer avant le déploiement matériel

- Destination du transfert : encore à définir (`rclone`, HTTP/API ou SFTP). En
  attendant, utiliser le backend `noop` et conserver les MP3 localement.
- Tranche ou mix à enregistrer, canal MIDI et séquences NRPN exacts.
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
