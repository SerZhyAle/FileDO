# FileDO - Connaissez votre stockage avant de lui faire confiance

<div align="center">

[![Go Report Card](https://goreportcard.com/badge/github.com/SerZhyAle/FileDO)](https://goreportcard.com/report/github.com/SerZhyAle/FileDO)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)
[![Windows](https://img.shields.io/badge/Platform-Windows-lightgrey.svg)](https://github.com/SerZhyAle/FileDO)

**Boîte à outils tout-en-un pour le stockage : Détection de fausse capacité • Test de vitesse • FileDO Commander • Recherche de doublons • Comparaison de dossiers • Effacement de l'espace libre • Fichiers protégés par mot de passe • Disques virtuels • Scripts & agents (CLI JSON)**

![La fenêtre de FileDO sur la page du test de capacité](msix/screenshots/capacity-fr.png)

![FileDO au travail: un test de vitesse d'un lecteur, puis la recherche de fichiers en double dans un dossier de photos](docs/assets/demo.gif)

*Dans la fenêtre: un test de vitesse d'un lecteur, puis les fichiers en double d'un dossier de photos ([MP4](docs/assets/demo.mp4)).*

</div>

---

## Démarrage Rapide

### Tâches Les Plus Courantes

```bash
# Vérifier la contrefaçon d'une clé USB/carte SD
filedo E: test del

# Test de performance du disque
filedo C: speed 100

# Effacement de l'espace libre
filedo D: fill 1000 del

# Recherche et gestion des doublons
filedo C: check-duplicates
filedo D:\Photos cd old del

# Copie avec suivi de progression
filedo folder C:\Source copy D:\Backup
filedo device E: copy F:\Archive
# Compter d'abord l'arborescence pour un temps restant exact (sinon la copie commence dès le premier fichier)
filedo folder C:\Source copy D:\Backup --precount
# Conserver des points de reprise locaux 7 jours pour les gros fichiers (16 Mo+) et reprendre après coupure
filedo copy D:\BigArchive.zip E:\Backup --resume

# Nettoyage rapide des dossiers
filedo folder C:\Temp wipe
filedo folder D:\Cache w

# Afficher les informations du disque
filedo C: info
```

### Vérification de lecture (check)

`filedo check <dossier>` lit les fichiers et marque comme endommagé celui qui se lit lentement (> 2,0 s) ou avec une erreur du périphérique. Les listes des fichiers endommagés et bien lus se trouvent dans `%LOCALAPPDATA%\FileDO\state` et désignent un fichier par son chemin, sa taille, son heure de modification ainsi que le volume et le fichier sur lesquels il a été enregistré : un fichier modifié, ou une copie au même chemin sur une autre carte sous la même lettre de lecteur, est relu ; les entrées des anciennes versions sans volume ne sont pas prises pour acquises. Un fichier uniquement en ligne (un espace réservé de OneDrive ou d'un autre cloud, ou un fichier hors ligne) n'est jamais ouvert - ni pendant un parcours, ni quand c'est justement lui qu'on vérifie -, donc rien n'est téléchargé. Il est compté comme `not-read(online-only)`, n'est jamais enregistré comme endommagé et rend l'exécution « vérification impossible » (code 2), sauf si un fichier endommagé a été trouvé (code 1).

### CHECK : options CLI (les options priment sur les variables d'environnement)

Les options reprennent les variables d'environnement `FILEDO_CHECK_*` et sont prioritaires. Ajoutez-les après `check <path>`.

- Général
	- `--threshold <sec>` (FILEDO_CHECK_THRESHOLD_SECONDS)
	- `--warmup <sec>` (FILEDO_CHECK_WARMUP_SECONDS)
	- `--warmup-idle <sec>` (FILEDO_CHECK_WARMUP_IDLE_RESET_SECONDS)
	- `--workers <int>` (FILEDO_CHECK_WORKERS)
	- `--buf-kb <int>` (FILEDO_CHECK_BUF_KB)
	- `--mode quick|balanced|deep` (FILEDO_CHECK_MODE)
	- `--balanced-min-mb <int>` (FILEDO_CHECK_BALANCED_MIN_MB)
	- `--min-mb <float>` / `--max-mb <float>` (FILEDO_CHECK_MIN_MB / FILEDO_CHECK_MAX_MB)
	- `--include-ext ".jpg,.png"` / `--exclude-ext ".bak,.tmp"` (FILEDO_CHECK_INCLUDE_EXT / FILEDO_CHECK_EXCLUDE_EXT)
- Limites
	- `--max-files <int>` (FILEDO_CHECK_MAX_FILES)
	- `--max-seconds <float>` (FILEDO_CHECK_MAX_DURATION_SEC)
	- `--max-duration <dur>` (FILEDO_CHECK_MAX_DURATION) - s'arrêter au bout de ce temps (500ms, 30s, 1h30m) et finir honnêtement sur « non prouvé », avec les comptes partiels
	- `--precount` / `--no-precount` (FILEDO_CHECK_PRECOUNT)
- Comportement et sortie
	- `--dry-run` (FILEDO_CHECK_DRYRUN)
	- `--verbose` (FILEDO_CHECK_VERBOSE)
	- `--quiet` (FILEDO_CHECK_QUIET)
	- `--resume` (FILEDO_CHECK_RESUME) - reprendre : ignorer les fichiers déjà lus sans erreur lors d'une exécution précédente (liste des fichiers sains)
	- `--reset` (FILEDO_CHECK_RESET) - oublier la liste des fichiers sains des exécutions précédentes et relire tous les fichiers
- Rapports
	- `--report csv|json` (FILEDO_CHECK_REPORT)
	- `--report-file <path>` (FILEDO_CHECK_REPORT_FILE)
- Cache des fichiers sains
	- `--good-list <path>` (FILEDO_CHECK_GOODLIST)
- E/S adaptée aux disques durs (un lecteur + régulation adaptative)
	- `--single-reader auto|on|off` (FILEDO_CHECK_SINGLE_READER)
	- `--ewma-alpha <float>` (FILEDO_CHECK_EWMA_ALPHA)
	- `--ewma-high-frac <float>` (FILEDO_CHECK_EWMA_HIGH_FRAC)
	- `--ewma-low-frac <float>` (FILEDO_CHECK_EWMA_LOW_FRAC)
	- `--max-sleep-ms <int>` (FILEDO_CHECK_MAX_SLEEP_MS)
	- `--sleep-step-ms <int>` (FILEDO_CHECK_SLEEP_STEP_MS)
	- `--hdd-sleep-ms <int>` (FILEDO_CHECK_HDD_SLEEP_MS) - pause fixe après chaque fichier pour chaque lecteur

Exemples :

```bash
# Mode équilibré, nombre de lecteurs et comptage préalable pour l'ETA
filedo check D:\Data --mode balanced --workers 6 --threshold 1.8 --precount

# Forcer un seul lecteur avec régulation adaptative pour HDD/USB
filedo check F:\Photos --single-reader on --ewma-alpha 0.2 --max-sleep-ms 250

# Filtrer par extensions, limiter le nombre de fichiers et enregistrer un rapport CSV
filedo check D:\Media --include-ext .jpg,.png --max-files 1000 --report csv --report-file D:\rep.csv

# Utiliser une liste de fichiers sains et une sortie discrète
filedo check D:\Data --good-list D:\check_files.list --quiet
```

- Temps de chauffe unique jusqu'à 10.0 s avant la première lecture (démarrage du disque)
- Les listes de fichiers endommagés et sains se trouvent dans `%LOCALAPPDATA%\FileDO\state` (jamais à côté de vos fichiers) et identifient chaque fichier par son chemin, sa taille et son heure de modification ; un fichier modifié est donc relu ; copy possède sa propre liste d'exclusion
- Un fichier déjà dans la liste des fichiers endommagés est signalé de nouveau sans être relu (code 1) ; un fichier ou dossier verrouillé ou illisible signifie « vérification impossible » (code 2), pas « endommagé » ; les lecteurs parallèles et Ctrl+C sont pris en charge
- Un fichier uniquement en ligne (espace réservé OneDrive ou d'un autre cloud, ou fichier hors ligne) n'est ni ouvert ni téléchargé ; `not-read(online-only)` signifie « vérification impossible » (code 2), sauf si un fichier endommagé a été trouvé (code 1)

### Installation

#### Option 1 - winget

```powershell
winget install SerZhyAle.FileDO
```

Installe les outils en ligne de commande (`filedo`, `filedo_check`, `filedo_fill`, `filedo_test`) et la fenêtre graphique `filedo_win` (une page par tâche), et les ajoute au `PATH`.

Également disponible dans le [Microsoft Store](https://apps.microsoft.com/detail/9PH1LPCMRG83) - les mêmes outils, installés et mis à jour par le Store.

Ou avec [Scoop](https://scoop.sh), depuis le bucket de l'auteur:

```powershell
scoop bucket add serzhyale https://github.com/SerZhyAle/scoop-bucket
scoop install serzhyale/filedo
```

Scoop installe les mêmes outils depuis le zip de la release, les ajoute tous les cinq à son `PATH` et crée dans le menu Démarrer une entrée **FileDO** pour la fenêtre; `scoop update filedo` le met à jour, `scoop uninstall filedo` le supprime.

#### Option 2 - Programme d'installation (setup EXE)

Téléchargez `FileDO-<version>-setup.exe` depuis les [releases](https://github.com/SerZhyAle/FileDO/releases/latest) et lancez-le. C'est cette option qui fait de FileDO un programme Windows ordinaire plutôt qu'un dossier d'exécutables:

- installe les fichiers dans `C:\Program Files\FileDO` et ajoute `filedo` au `PATH` système;
- crée une **entrée dans le menu Démarrer** et une **icône sur le bureau** pour la fenêtre FileDO (`filedo_win.exe`) et une seconde entrée du menu Démarrer, **FileDO Disk Manager**, qui ouvre directement le Gestionnaire de disques (`filedo_win.exe --disks`);
- enregistre l'**intégration à l'Explorateur**: un groupe `File DO..` dans le menu contextuel des fichiers et des dossiers - Secure (garder, supprimer ou effacer l'original, ou un nom de conteneur aléatoire), Unsecure (en option, supprimer le conteneur ou démarrer aussitôt le fichier restauré), Wipe this file, Check this file, Info - ainsi que le type de document `.fd-sec` avec sa propre icône: le double-clic est exactement l'entrée Unsecure and start: une console y demande le mot de passe, restaure l'original sous son vrai nom dans `%LOCALAPPDATA%\FileDO\reveal` - un dossier que seuls ce compte et le système peuvent lire -, le confie au programme auquel appartient sa véritable extension, puis retire cette copie à la fermeture de la fenêtre de console. Sous Windows 11, le programme d'installation enregistre le menu traduit de premier niveau de l'Explorateur (les entrées de restauration n'apparaissent que pour les conteneurs `.fd-sec`, et **Open in FileDO Commander** s'ajoute aux dossiers, au fond d'un dossier et aux lecteurs quand Commander est installé; sur les dossiers, Windows 11 regroupe les deux entrées sous `FileDO`) sans mode développeur ni certificat racine personnalisé, en l'ignorant si la version du Store est installée pour éviter les doublons et en conservant le repli classique sous *Afficher d'autres options* pour les installations restreintes, non élevées ou exécutées sous `SYSTEM`;
- enregistre le **type `.fdd` des conteneurs de disque** (fonctionnalité *Disk container files (.fdd)*): sa propre icône, un double-clic qui ouvre la fenêtre FileDO et monte le disque virtuel, et *Mount read-only* et *Unmount* dans le menu contextuel - voir la section *Disques virtuels* plus bas.

Le programme d'installation n'est pas signé numériquement: au premier lancement, Windows peut afficher *Windows a protégé votre ordinateur* puis demander les droits d'administrateur. Comparez le SHA256 (le fichier `.sha256` publié à côté du téléchargement; `certutil -hashfile FileDO-<version>-setup.exe SHA256`), puis choisissez *Informations complémentaires* et *Exécuter quand même*. Pourquoi l'avertissement apparaît, à quoi servent les droits d'administrateur et ce que FileDO ne fait jamais: [Windows warned you about FileDO](https://serzhyale.github.io/FileDO/guides/install-trust.html) (page en EN/RU/UA).

Ces trois derniers points sont des fonctionnalités que l'on peut décocher sur la page « Choose what to install » du programme d'installation, puis activer ou désactiver plus tard via **Modifier** dans « Applications et fonctionnalités ». Sans surveillance:

```powershell
FileDO-<version>-setup.exe /quiet
FileDO-<version>-setup.exe /uninstall
```

La même release publie aussi le `FileDO-<version>-windows-x64.msi` nu - c'est exactement ce fichier qui se trouve dans le setup EXE - pour les outils de déploiement qui veulent le paquet et les noms de fonctionnalités directement:

```powershell
msiexec /i FileDO-<version>-windows-x64.msi /qn ADDLOCAL=Main,ExplorerIntegration,DiskContainerIntegration,DesktopShortcut
msiexec /i FileDO-<version>-windows-x64.msi /qn ADDLOCAL=Main   # sans entrées de l'Explorateur, sans type .fdd, sans icône
```

La désinstallation retire tout ce que le programme d'installation a écrit, y compris les entrées de registre.

#### Option 3 - Microsoft Store (MSIX)

Un paquet, trois entrées: la tuile **FileDO**, la tuile du gestionnaire de fichiers **FileDO Commander** (aussi `filedo_commander`) et la commande `filedo` dans le `PATH`. Sous Windows 11, la version du Store inclut le menu contextuel de premier niveau de l'Explorateur avec des libellés traduits (via une commande Explorateur empaquetée dans un substitut COM): `File DO..` sur les fichiers et les dossiers (les entrées de restauration n'apparaissent que pour les conteneurs `.fd-sec`) et **Open in FileDO Commander** sur les dossiers, le fond d'un dossier et les lecteurs; sur les dossiers, Windows 11 regroupe les deux entrées sous `FileDO`. Elle prend **bien** en charge le type de fichier `.fd-sec`: un double-clic sur un conteneur ouvre la fenêtre FileDO sur la page *Ouvrir un fichier secret* avec ce conteneur déjà choisi, et le mot de passe y est demandé. Elle prend aussi en charge le type `.fdd`, mais sans entrées de montage dans le menu, car la version du Store ne peut pas monter de disque virtuel: un double-clic ouvre la fenêtre FileDO sur ce conteneur, où l'on peut le lire, le vérifier et l'exporter - voir la section *Disques virtuels* plus bas.

#### Option 4 - Téléchargement manuel

1. **Télécharger**: obtenez `FileDO-<version>-windows-x64.zip` depuis les releases et décompressez-le où vous voulez. Gardez tous les fichiers extraits ensemble : la fenêtre et Commander partagent les fichiers d’exécution .NET qui se trouvent à côté d’eux.
2. **GUI**: `filedo_win.exe` est dans l'archive - lancez-le à côté de `filedo.exe`
3. **Exécution**: depuis la ligne de commande ou via l'interface graphique

#### Intégration à l'Explorateur sans programme d'installation

winget, Scoop, l'archive portable et `go install` ne lancent aucun programme d'installation et n'enregistrent donc rien. Le même groupe et le même type de document se demandent soi-même - et se reprennent de la même façon:

```powershell
filedo fdsec register              # pour cet utilisateur
filedo fdsec register -all-users   # pour toute la machine (console élevée requise)
filedo fdsec unregister            # retire exactement ce qui a été écrit
```

FileDO ne retire que ce qu'il a marqué comme sien: un type de document qui appartient désormais à un autre programme reste intact, et celui qui possédait `.fd-sec` avant FileDO le récupère. Les entrées ajoutées avec `fdsec register` restent classiques et se trouvent sous *Afficher d'autres options* sous Windows 11.

#### FileDO Service (facultatif)

`filedoserv` indexe vos disques locaux, pour que `list` et `sizes` répondent tout de suite. C’est un `FileDOServ-<version>-x64.msi` à part dans les releases sur GitHub (Windows x64 uniquement, droits d’administrateur, un seul compte autorisé, sans signature de code). Il ne fait partie d’aucun paquet FileDO, ni de winget, ni du Store. [Guide](https://serzhyale.github.io/FileDO/fr/guides/filedoserv.html).

---

## Opérations Principales

<table>
<tr>
<td width="50%">

### Test de Périphériques

Guide : [Vérifier un stockage](https://serzhyale.github.io/FileDO/fr/guides/check-storage.html).

```bash
# Informations
filedo C: info
filedo D: short

# Détection de fausse capacité
filedo E: test
filedo F: test del

# Test de performance
filedo C: speed 100
filedo D: speed max
```

</td>
<td width="50%">

### Opérations Fichiers et Dossiers

Guides : [Doublons, copie et comparaison](https://serzhyale.github.io/FileDO/fr/guides/files-and-copies.html) et [Effacer et écraser](https://serzhyale.github.io/FileDO/fr/guides/erase.html).

```bash
# Analyse de dossier
filedo C:\temp info
filedo . short

# Test de performance
filedo C:\data speed 100
filedo folder . speed max

# Opérations réseau
filedo \\server\share test
filedo network \\nas\backup speed 100

# Opérations par lots
filedo from commands.txt
filedo batch script.lst

# Nettoyage
filedo C:\temp clean
```

</td>
</tr>
</table>

---

## Fichiers secrets (`.fd-sec`)

Guide : [Fichiers secrets](https://serzhyale.github.io/FileDO/fr/guides/fd-sec-containers.html).

Un fichier - ou un dossier, toute son arborescence - entre dans un conteneur, derrière un mot de passe, et
en ressort - depuis la ligne de commande, depuis le menu de l'Explorateur, ou depuis les pages du groupe
**Protéger** dans la fenêtre. Le vrai nom de l'original, sa taille réelle et ses horodatages y sont
scellés, et pour un dossier le chemin, la taille et les horodatages de chaque élément ; le conteneur
lui-même ne révèle que sa propre taille, son nom visible et ses horodatages (`rename` crée un bloc de
données anonyme). Rien sur le disque ne distingue un conteneur de dossier d'un conteneur de fichier.

```bash
# Empaqueter (le mot de passe est demandé deux fois, sans écho)
filedo report.docx secure

# Empaqueter et se débarrasser de l'original - récupérable, puis la manière forte
filedo report.docx secure del p:hunter2
filedo report.docx secure wipe p:hunter2

# Le récupérer sous son nom scellé, ou dans ce dossier
filedo report.fd-sec unsecure
filedo report.fd-sec unsecure here

# L'ouvrir dans le programme auquel il appartient, sans le déballer
filedo report.fd-sec reveal

# Un dossier s'empaquette de la même façon en un seul fichier, et revient avec toute son arborescence
filedo "Impots 2025" secure
filedo "Impots 2025.fd-sec" unsecure to D:\Restored

# La suite discrète : une clé plus dure, aucune trace d'alignement - mais seul FileDO l'ouvre
filedo report.docx secure suite2
```

Un dossier est empaqueté en entier - sous-dossiers vides compris - et restauré en entier : d'abord dans un
dossier temporaire neuf, mis à sa place seulement une fois chaque fichier vérifié, et jamais dans ni
par-dessus un dossier qui existe déjà (avec `-y`, sous un nom suffixé d'un numéro). Un dossier qui
contient une jonction, un lien symbolique ou un point de montage est refusé plutôt que suivi. `del` et
`wipe` ne retirent l'arborescence d'origine qu'après la relecture du conteneur, et seulement si le dossier
n'a pas changé depuis l'empaquetage. `reveal` ouvre un fichier : il refuse donc un conteneur de dossier et
renvoie vers `unsecure`.

`suite2` scelle un fichier (pas un dossier) avec la suite 2 au lieu de la suite 1 par défaut : une clé
Argon2id à 256 Mio repliée avec un poivre et XChaCha20-Poly1305 en trames de 64 Kio, si bien que le fichier
est du bruit dès son premier octet, sans même le motif de longueur par grappes de 512 octets de la suite 1.
Il garde le vrai nom, la taille réelle et l'heure du chiffrement, mais pas les horodatages propres de
l'original - le fichier restauré reçoit l'heure actuelle. Seul FileDO à partir de cette version l'ouvre :
les anciennes versions de FileDO le signalent comme endommagé ou comme un mauvais mot de passe, et les
applications FastMediaSorter ne peuvent pas l'ouvrir, donc la suite 1 reste celle par défaut. `unsecure`,
`reveal`, `fdsec info` et `fdsec verify` trouvent la suite eux-mêmes ; rien d'autre ne change, et un mot de
passe vide reste un simple camouflage.

Cinq choses dites franchement, car une fonction de sécurité qui se surestime vaut moins que rien :

- **Un mot de passe vide n'est qu'un camouflage - aucun secret.** Il est accepté, et chaque surface qui
  prend un mot de passe dit ce qu'il vaut au moment même où on le tape.
- **`wipe` réduit les chances de récupération et ne promet rien.** Sur SSD et sur les systèmes de fichiers
  à copie sur écriture ou journalisés, écraser un fichier sur place ne garantit pas que les anciens blocs
  ont disparu.
- **`wipe` n'écrase jamais un fichier qui a un autre lien physique.** L'écrasement sur place atteint tous
  les noms du fichier : l'original est donc conservé et l'exécution le dit ; retirez d'abord les liens en
  trop, ou utilisez `del`.
- **Une copie révélée vit dans `%LOCALAPPDATA%\FileDO\reveal`**, en lecture seule, lisible par ce compte
  et le système uniquement. Elle disparaît quand vous le dites, ou quand le programme qui l'a ouverte la
  relâche.
- **`unsecure start` - le double-clic - place sa copie dans ce même dossier protégé**, et non à côté du
  conteneur, puis la retire à la fermeture de la fenêtre de console. Cette copie est votre propre
  fichier, pas une vue en lecture seule; si le programme la garde ouverte à cet instant, le prochain
  démarrage de FileDO la balaie. Pour garder le fichier, utilisez `unsecure` tout court.
- **Après une coupure de courant, cette copie reste sur le disque jusqu'au prochain démarrage de FileDO**,
  qui la balaie. Rien d'autre ne le fera.

Il n'y a pas de clé de récupération : un mot de passe oublié, c'est un fichier perdu. L'original est
conservé tant que vous ne demandez pas son retrait, et rien n'est supprimé avant que le conteneur n'ait
été écrit, relu et vérifié. Les exécutables et les scripts ne sont jamais lancés depuis un conteneur -
ils sont extraits et leur emplacement est indiqué.

Dans la fenêtre, le groupe **Protéger** porte les trois mêmes opérations sous forme de pages : le mot de
passe est masqué, saisi deux fois à l'empaquetage, et transmis à `filedo.exe` hors de vue - il n'atteint
aucune ligne de commande, aucun rapport d'exécution et aucun fichier d'historique. Un double-clic sur un
`.fd-sec` n'ouvre pas cette fenêtre - il exécute **Unsecure and start** dans la console, exactement comme
l'entrée du même nom dans le menu de l'Explorateur.

---

## Sauvegarde et restauration

Guide : [Un dossier dans un seul fichier de sauvegarde](https://serzhyale.github.io/FileDO/fr/guides/fd-sec-containers.html#backup).

Un dossier, un lecteur entier ou un partage réseau entre dans un seul fichier - un `.zip` ordinaire que
tout outil zip ouvre sur n'importe quel ordinateur, ou ce zip scellé dans un conteneur `.fd-sec` derrière
un mot de passe - et revient à son ancienne adresse ou à une nouvelle. Avant l'empaquetage, FileDO lit un
échantillon du contenu pendant 10 secondes au plus et choisit lui-même la densité de compression : les
photos et les vidéos sont stockées telles quelles, les textes et les documents sont compressés davantage ;
le niveau choisi et la durée de la sonde sont affichés, et `level <0-9>` impose la densité à la place.

```bash
# D:\Photos-<yyMMddHHmm>.zip à côté du dossier ; tout outil zip l'ouvre
filedo backup D:\Photos

# Ailleurs, à la densité que vous indiquez
filedo backup D:\Photos to E:\Bak level 9

# Scellé dans Photos-<yyMMddHHmm>.fd-sec (mot de passe demandé deux fois) ; keep-zip garde aussi le zip
filedo backup D:\Photos sec

# Un dossier réseau de la même façon ; un lecteur entier demande le mot root et votre oui après l'estimation
filedo backup \\nas\share\Docs
filedo backup E:\ root

# Un jeu numéroté des 7 dernières dans E:\Bak : Photos_001.zip .. Photos_007.zip ; une fois 7 présentes, la nouvelle remplace la plus ancienne
filedo backup D:\Photos to E:\Bak gen 7

# Le jeu nommé par stem au lieu du nom du dossier, et scellé : Docs_001.fd-sec ..
filedo backup D:\Photos to E:\Bak gen 7 stem Docs sec

# Rétention par jours dans E:\Bak : retirer les fichiers du jeu de plus de 7 jours après vérification et renommage
filedo backup D:\Photos to E:\Bak keep-days 7

# Garder la première sauvegarde de chaque mois pour toujours, nommée par stem et scellée
filedo backup D:\Photos to E:\Bak stem Docs keep-days 7 keep-monthly sec

# Reconstruire le dossier à côté de l'archive, ou à une autre adresse
filedo restore Photos-2611101530.zip
filedo restore Photos-2611101530.fd-sec to D:\

# Vérifier une sauvegarde enregistrée (zip ou scellée) à la demande sans la décompresser ni la modifier
filedo backup verify Photos-2611101530.zip
filedo backup verify Photos-2611101530.fd-sec

# Un zip ordinaire peut porter un nom de paquet : le lire, regarder dedans, en sortir une entrée, y ajouter des fichiers dans l'ordre nommé
filedo backup D:\Build to E:\Out\app.apks
filedo backup verify E:\Out\app.apks
filedo archive list E:\Out\app.apks
filedo archive extract E:\Out\app.apks --entry base.apk --out D:\Work\base.apk
filedo archive add E:\Out\app.apks D:\Work\extra.apk D:\Work\notes.txt
```

- **Le résultat est un seul fichier nommé `<source>-<yyMMddHHmm>`** : le nom du dossier (ou du lecteur)
  empaqueté, un tiret, puis l'année, le mois, le jour, l'heure et la minute de la sauvegarde, avec `.zip` -
  ou `.fd-sec` si elle est scellée. La sauvegarde de `D:\Photos` faite le 17 novembre 2026 à 16 h 52
  s'appelle `Photos-2611171652.zip`. Sans `to`, le fichier est écrit à côté du dossier (la sauvegarde d'un
  lecteur, dans le dossier courant) ; `to` indique un autre dossier ou un nouveau nom de fichier.
- **Le zip garde le nom du dossier, jamais son chemin**, si bien qu'une sauvegarde ordinaire confiée à
  quelqu'un d'autre ne montre pas comment votre disque est organisé. `restore` reconstruit le dossier à
  côté de l'archive ; `to <dossier>` indique toute autre adresse, l'ancienne comprise.
- **Rien n'est complété ni remplacé.** Un dossier qui existe déjà à la destination reste tel quel :
  `restore` propose d'écrire à côté sous le nom `<nom>-1`, et `suffix` répond oui dans un traitement par
  lots. Un nom d'archive existant n'est jamais écrasé non plus.
- **Une archive dont les noms d'entrée sortiraient de la destination** - `..`, un chemin absolu, une
  lettre de lecteur, un nom de périphérique comme `CON` - est refusée en entier, avant que rien ne soit
  écrit.
- **Le lecteur de Windows lui-même est refusé** ; sur un autre lecteur entier, le fichier d'échange, le
  fichier d'hibernation et `System Volume Information` sont ignorés, et l'exécution le dit. L'archive n'est
  jamais écrite dans le dossier qu'elle emballe.
- **Une jonction ou un lien symbolique dans la source refuse la sauvegarde** et nomme l'entrée ;
  `skip-links` laisse les liens de côté et les liste un par un, si bien qu'une copie incomplète n'est
  jamais silencieuse.
- **Ce qui est conservé** : les fichiers, les dossiers vides et l'heure de modification de chaque fichier.
  Les autorisations, les flux de données alternatifs et les liens ne le sont pas.
- **Une exécution arrêtée (Ctrl+C) ne laisse aucune archive** - seuls les fichiers terminés reçoivent leur
  nom définitif. Une sauvegarde scellée avec un mauvais mot de passe, un fichier qui n'est pas un conteneur
  et un conteneur endommagé aboutissent à la même réponse, comme pour `unsecure` ; `del` supprime l'archive
  après une restauration réussie.
- **Un jeu numéroté garde les N dernières sauvegardes.** `gen <1-999>` indique combien en garder et active
  le jeu ; `to` désigne alors le dossier, et `stem <nom>` nomme le jeu (une seule partie de nom de
  fichier ; par défaut le nom du dossier, si bien que deux dossiers de même nom reçoivent deux `stem`
  différents). Les fichiers s'appellent `<stem>_001.zip` .. `<stem>_NNN.zip`, en `.fd-sec` avec `sec`. Le
  numéro se lit dans le seul dossier - le fichier le plus récent du jeu, selon l'heure de modification,
  donne le suivant, `001` après le dernier numéro -, si bien qu'un redémarrage ou une mise à jour ne peut
  pas le dédoubler, et qu'un numéro manquant n'arrête pas l'exécution. Quand le jeu est plein, le nouveau
  fichier est d'abord construit sous un nom provisoire puis relu ; seulement ensuite le plus ancien est
  supprimé et le nouveau renommé à sa place - un fichier au plus par exécution, uniquement un nom du jeu,
  et une exécution échouée ou arrêtée ne supprime rien. Le dossier doit avoir de la place pour un fichier
  de plus que ce que le jeu contient pendant que l'exécution travaille. `keep-zip` ne va pas avec `gen`.
  Avec `--events`, le résultat porte `generation`, `retiredGeneration` (0 = aucun) et `keepCount`.
- **La rétention par jours retire les anciennes sauvegardes tout en gardant la première de chaque mois.**
  `keep-days <1-999>` retire les fichiers du jeu `<stem>-<yyMMddHHmm>.zip` (`.fd-sec` avec `sec`) de plus
  de N jours selon l'heure locale lue dans le seul nom du fichier - l'heure de modification n'est jamais lue,
  afin qu'un dossier synchronisé ne fausse pas le tri ; `to` désigne un dossier et `stem <nom>` nomme le jeu.
  Ajoutez `keep-monthly` pour conserver indéfiniment le fichier le plus ancien de chaque mois civil. Le
  nouveau fichier est d'abord construit sous un nom provisoire, relu et renommé à sa place ; seulement ensuite
  les fichiers expirés sont retirés (plusieurs peuvent être retirés en une exécution ; une exécution échouée
  ou arrêtée ne supprime rien). `keep-days` ne se combine pas avec `gen` ni `keep-zip`, et `keep-monthly`
  exige `keep-days`. Avec `--events`, le résultat porte `retiredCount`, `keptCount`, `keepDays` et (avec
  `keep-monthly`) `monthlyKept`.
- **Vérifier une sauvegarde enregistrée à la demande sans la décompresser.** `filedo backup verify <archive.zip|archive.fd-sec>`
  lit l'archive du début à la fin, contrôle chaque chemin de restauration et vérifie la somme de contrôle de
  chaque fichier sans rien écrire à côté de l'archive ni la modifier ; une sauvegarde scellée demande son mot
  de passe, authentifie d'abord le conteneur puis vérifie le zip dans un dossier temporaire privé supprimé à
  la fin ou à l'annulation. Elle renvoie `Passed` (code 0), `Failed` en cas de dommage (code 1 pour un zip ;
  20 ou 21 pour un conteneur scellé) ou `Not proven` si un lecteur, un partage, des droits ou un verrou ont
  empêché la lecture.
- **Un zip ordinaire peut porter une extension de paquet.** `backup` et `archive` écrivent le zip sous `.zip`, `.apk`,
  `.apks`, `.aab`, `.jar`, `.msix` ou `.appx` quand `to` nomme un tel fichier ; la ligne de réponse indique
  `ZIP format` et, avec `--json`, `data.format` vaut `zip`. `restore`, `backup verify`, `archive list`,
  `archive extract` et `archive add` lisent un tel fichier comme n'importe quel zip. Toute autre extension est refusée
  (code 10). Une sauvegarde scellée est toujours `.fd-sec` ; le zip qu'elle contient et le zip ordinaire que `keep-zip`
  laisse à côté restent `.zip`, et une destination scellée nommée `.apks` est refusée.
- **Regarder dans un zip et en sortir une entrée.** `filedo archive list <zip>` affiche chaque entrée avec ses tailles
  et sa somme de contrôle CRC-32 et ne modifie rien (`--json` porte `entryCount` et `entries`).
  `filedo archive extract <zip> --entry <chemin> --out <fichier>` écrit une entrée dans le fichier sous un nom partiel,
  vérifie son CRC-32 et ne donne son nom au fichier qu'ensuite ; un fichier existant reste intact et la commande refuse
  (code 10) tant que `--replace` n'est pas donné ; une entrée de dossier est refusée. Avec `--dry-run`, `extract`
  montre ce qu'elle écrirait.
- **Ajouter des fichiers et des dossiers à un zip existant.** `filedo archive add <zip> <fichier|dossier>..
  [--name-in-archive <chemin>] [--replace]` prend un dossier avec tout son contenu et le fusionne avec un dossier déjà
  présent (une jonction ou un lien symbolique à l'intérieur est refusé). La commande ajoute dans l'ordre donné et laisse chaque autre entrée identique octet pour octet ; un nom
  déjà présent dans le zip est refusé, sauf si `--replace` met le nouveau fichier à la place de cette entrée. Le
  nouveau zip est écrit à côté de l'ancien, relu, comparé au plan, et ne prend la place de l'ancien qu'ensuite : un
  arrêt ou une relecture échouée laisse l'ancien zip intact. `--dry-run` montre le plan. Un conteneur `.fd-sec` scellé
  est refusé par les trois commandes ; l'ajout à un `.apk` signé supprime son bloc de signature APK - signez le paquet
  ensuite. `list`, `extract` et `add` après `archive` sont des commandes à part entière ; une source portant l'un de
  ces noms s'écrit `.\list`.
- **Lire aussi les 7z et rar.** `archive list`, `extract` et `test` ouvrent aussi les `.7z`, `.rar` et `.cbr`
  (solides, auto-extractibles et en plusieurs volumes) sans 7-Zip ni WinRAR, et `archive extract` décompresse un
  `.gz` seul. Ces formats sont en lecture seule ; les archives 7z et RAR protégées par mot de passe sont refusées.
- **Une sauvegarde est une copie entière, faite quand vous la lancez** - il n'y a ni planification, ni
  historique des sauvegardes précédentes, ni couche incrémentale ; un jeu numéroté ou la rétention par jours
  n'est qu'une rotation bornée de copies entières, et la planification reste la vôtre. Un fichier seul va
  dans un conteneur avec `secure`.

Dans la fenêtre, le groupe **«Protéger»** porte les trois opérations sous forme de pages - **«Sauvegarder
un dossier»**, **«Restaurer une sauvegarde»** et **«Vérifier une sauvegarde»** - et la page **«Commande»**
les construit aussi (`backup`, `backup sec`, `restore`, `backup verify`). Le mot de passe est saisi hors de vue (deux fois pour une sauvegarde scellée) et
n'atteint aucune ligne de commande. À l'étape 3 de la page **«Sauvegarder un dossier»**, on demande aussi
combien de sauvegardes garder dans un jeu ou combien de jours conserver les sauvegardes datées (avec le
choix de garder la première de chaque mois) et comment nommer le jeu.

---

## Disques virtuels (`.fdd`)

Guide : [Disques virtuels](https://serzhyale.github.io/FileDO/fr/guides/virtual-disks.html).

Un conteneur est un fichier `.fdd` ordinaire qui contient un volume entier. Monté, c'est une lettre de
lecteur comme une autre; démonté, c'est un fichier que l'on peut copier, sauvegarder ou lire avec FileDO
seul, sans le monter. Le format est publié en entier comme contrat `FDD-FORMAT`, et ce que doit faire un
programme qui le lit ou l'écrit comme `FDD-BEHAVIOUR` - les données ne dépendent donc pas de la survie de
FileDO.

```bash
# Créer un conteneur de 20 Go (plain: le fichier grandit à l'écriture), puis le monter
filedo vd new work.fdd 20G
filedo work.fdd mount

# Enregistrer, marquer comme fermé proprement, détacher
filedo X: unmount

# Un conteneur chiffré: vault demande toujours un mot de passe (deux fois)
filedo vd new private.fdd 5G vault

# Lire sans monter - sans droits d'administrateur, rien n'est écrit dans le conteneur
filedo work.fdd info
filedo work.fdd verify
filedo work.fdd export D:\work.vhd vhd

# Modifier tant qu'il n'est pas monté
filedo work.fdd grow 40G
filedo private.fdd pass
filedo private.fdd clone open-copy.fdd nopass
```

Quatre profils pour `vd new`: `plain` grandit à mesure qu'il se remplit, `fast` réserve toute la taille
tout de suite, `ram` garde le volume en mémoire tant qu'il est monté et l'enregistre dans le fichier toutes
les quelques secondes (un plantage perd ce qui a été écrit depuis le dernier enregistrement), et `vault` est
toujours chiffré. `seal` écrit une copie en lecture seule pour toujours, `clone` une copie modifiable avec
sa propre identité, `compact` rend au lecteur la place inutilisée du fichier. `format` efface le volume
(`fs ntfs` ou `fs exfat`) et `destroy` supprime le fichier du conteneur (`wipe` l'écrase d'abord): les deux
demandent d'abord, et les deux refusent un conteneur monté - aucune option ne lève ce contrôle. `chkdsk` vérifie le volume d'un conteneur non monté sans rien écrire, et `chkdsk fix` y lance `chkdsk /f` - la réparation d'un conteneur qui n'a pas été fermé proprement - en demandant d'abord.
`vd add work.fdd as work` lui donne un nom court, `vd list` et `vd status` montrent ce qui est connu et ce
qui est monté, et `vd auto work logon` monte un conteneur camouflé à l'ouverture de votre session.
`vd guard on` active le gardien d'arrêt: quand votre session se termine - un arrêt, un redémarrage ou une
déconnexion, jamais la mise en veille -, il enregistre d'abord les disques `ram`, puis démonte chaque conteneur
monté, pour que chacun soit fermé proprement; `vd guard status` montre sa dernière exécution. Un `.vhd`,
`.vhdx` ou `.iso` se monte par les moyens de Windows lui-même: `filedo disk.vhdx mount`.

Deux mots, deux promesses différentes, et FileDO ne les confond jamais:

- **Sans mot de passe, un conteneur est camouflé, pas chiffré.** Le camouflage soustrait le volume à un
  coup d'œil rapide et aux outils qui cherchent des images disque - mais pas à quiconque a le fichier et
  FileDO.
  `info` dit lequel des deux cas vous avez devant vous.
- **Avec un mot de passe, il est chiffré**: sans lui, le fichier est illisible. Il n'y a aucune
  récupération - un mot de passe oublié est un conteneur perdu. `pass` change le mot de passe sans réécrire
  les données; les copies du fichier faites auparavant s'ouvrent donc toujours avec l'ancien.
- **Un mot de passe n'est jamais retiré sur place.** Un nouveau mot de passe vide est refusé; à la place,
  `clone <new.fdd> nopass` écrit une copie camouflée, et l'original chiffré reste tel quel.
- **Le chiffrement protège le fichier, pas un volume monté.** Tant qu'il est monté, tout programme que vous
  lancez peut le lire, comme n'importe quel lecteur. Un `export` d'un conteneur chiffré n'est pas chiffré
  non plus, et avec `ram` et un mot de passe, Windows peut paginer des données non chiffrées dans le
  fichier d'échange.
- **`verify` lit, il ne prouve rien.** Il lit les en-têtes, la carte et chaque cluster alloué et signale les
  dommages (code 21), mais le format 1.0 ne garde aucune somme de contrôle des données: elles sont donc
  lues, pas vérifiées.

Ce qu'il faut à la plateforme, dit franchement:

- **Windows uniquement.** La lettre de lecteur vient de l'initiateur iSCSI intégré à Windows, qui parle à un
  serveur de blocs dans `filedo.exe`; ce serveur n'écoute que sur 127.0.0.1 - rien ne quitte cet
  ordinateur, et le conteneur ne passe jamais par aucun réseau - sauf si vous le partagez vous-même (voir plus bas).
- **Monter demande des droits d'administrateur.** `mount`, `unmount`, `save`, `format`, `chkdsk` et `vd auto` demandent à
  Windows l'accord d'un administrateur pour l'étape de l'initiateur; le mot de passe n'y va jamais, et le
  serveur de blocs lui-même ne tourne jamais avec des droits élevés. Un lot n'affiche jamais cette
  demande - lancez-le depuis une console administrateur. Si le service Initiateur iSCSI de Microsoft ne
  peut pas être utilisé, l'exécution se termine avec le code 23 et rien n'est monté.
- **La version du Microsoft Store ne peut pas monter de disque.** Une application empaquetée ne peut ni
  configurer l'initiateur iSCSI ni demander des droits d'administrateur, donc `mount`, `unmount`, `save`,
  `format`, `chkdsk`, `vd auto`, `vd guard` et `vd register` s'y terminent avec le code 22. `info`, `verify`, `export`,
  `compact`, `grow`, `seal`, `clone`, `pass`, `destroy`, `vd new`, `vd list`, `vd status`, `vd add` et
  `vd forget` y fonctionnent aussi; pour monter, prenez le setup ou la version portable sur GitHub.
- **Un montage survit à la fenêtre.** Fermer la fenêtre FileDO laisse le lecteur et son serveur en place,
  et une nouvelle fenêtre les liste de nouveau; démontez dans le Gestionnaire de disques, sur les pages du groupe *Disques* ou avec
  `filedo X: unmount`.

Dans le **Gestionnaire de disques**, sélectionnez un disque sur fichier enregistré et **Partager via Fast Media Sorter & Sharing..** dans les détails ou le menu Plus (`Ctrl+Shift+S`). Démarrez d’abord Share Manager. Si le worker est inaccessible, le dialogue propose une nouvelle vérification et la [page d’installation](https://serzhyale.github.io/FastMediaSorter_Lite/) ; cela ne prouve pas une installation absente. Activez si nécessaire le composant FileDO facultatif. L’installateur de bureau n’est pas signé. Lecture et écriture par défaut, la lecture seule se coche ; les disques sealed restent en lecture seule. Choisissez le nom du dossier et éventuellement son ouverture aux appareils associés. Un disque monté par FileDO est déconnecté proprement après confirmation ; la RAM est enregistrée par la déconnexion normale. Acceptez explicitement de désactiver le montage automatique FileDO ; un mode `keep` manuel s’arrête à la déconnexion. Le démarrage FMS s’active séparément. **Fermer le disque partagé** conserve l’enregistrement ; **Arrêter le partage** le supprime avec sa clé de démarrage enregistrée. En cas d’échec, les étapes terminées restent appliquées : actualisez, réessayez l’action restante ou arrêtez le partage avant de rétablir explicitement le montage local et la politique automatique antérieure. Associez les appareils via Share Manager. Les fichiers sont publiés via SFTP, sans partage SMB Windows. Le mode session exige une connexion ; un service fonctionne sans connexion. Disques sur partition et contrôles externes Store non vérifiés sont indisponibles ici ; utilisez la version de bureau. La page pas a pas - preconditions, chaque dialogue et le retablissement - est [Partager les disques FileDO avec Fast Media Sorter](https://serzhyale.github.io/FileDO/fr/guides/fms-sharing.html).

**Partage d'un disque via Fast Media Sorter for Windows (facultatif).** Si Fast Media Sorter for Windows est
installé, `vd share work.fdd on` propose un disque aux téléphones et tablettes que vous lui avez associés,
comme un dossier de plus ; `vd open`, `vd close` et `vd autostart` l'ouvrent pour eux, le ferment et le
rouvrent après un redémarrage. FileDO n'ouvre aucune connexion réseau pour cela - il parle à ce programme par
un canal local, et c'est ce programme qui sert les fichiers. Un disque chiffré se déverrouille ici, sur ce PC,
jamais depuis le téléphone ; tant qu'il est ouvert, chaque appareil associé peut lire ses fichiers, et `vd
autostart` garde son mot de passe sur ce PC, protégé pour ce programme, jusqu'à ce que vous désactiviez le
démarrage automatique, arrêtiez le partage ou changiez le mot de passe. Un disque partagé est détenu par ce
programme : `mount` le refuse tant qu'il le détient ; `vd status` indique qui le détient. Seule l'édition
Serveur de Fast Media Sorter for Windows garde les disques partagés disponibles quand personne n'est connecté.

Codes de sortie d'une commande de conteneur suivent la table unifiée: 0 terminé (ainsi que la fermeture propre de `reveal`), 10 erreur de syntaxe ou confirmation refusée, 11 cible absente ou non prête, 12 autorisation refusée, 13 espace insuffisant, 14 erreur d'E/S ou nom de destination impossible, 15 erreur réseau, 16 arrêté, 20 mauvais mot de passe ou altération, 21 endommagé, 22 non pris en charge, 23 transport indisponible, 24 occupé (monté, ouvert ou verrouillé). Dans un lot, 20/21 deviennent 1 et les autres codes 20-24 deviennent 2.

Dans l'Explorateur, la fonctionnalité *Disk container files (.fdd)* du setup (`DiskContainerIntegration`)
donne à `.fdd` son icône et trois entrées qui ouvrent la fenêtre FileDO. Un double-clic monte: un conteneur
camouflé fermé proprement tout de suite; un conteneur chiffré demande son mot de passe dans la fenêtre,
jamais sur une ligne de commande; un conteneur qui n'a pas été fermé proprement le dit d'abord, avec l'heure
de son dernier enregistrement complet, et attend; un conteneur déjà monté ouvre son lecteur. Le menu
contextuel ajoute *Mount read-only* et *Unmount* (sous Windows 11, sous *Afficher d'autres options*). Sans
programme d'installation, `filedo vd register` écrit la même chose (`-all-users` pour toute la machine), et
`filedo vd unregister` la retire. Dans la fenêtre, le groupe **Disques** a une page par opération et nomme
les deux protections exactement comme la console.

Le **Gestionnaire de disques** (en anglais *Disk manager*) est une seconde fenêtre du même `filedo_win.exe` - pas un nouveau programme - avec une ligne par disque virtuel: les disques de votre liste, ceux qui sont montés maintenant et les images VHD, VHDX ou ISO que FileDO a montées. Chaque ligne dit son état en toutes lettres à côté d'une icône (*Monté*, *Monté, lecture seule*, *Monté, 180 MiB non enregistrés* pour un disque `ram`, *Serveur disparu - volume hors ligne*, *Image montée*, *Fichier absent*, *Un autre conteneur se trouve à ce chemin*, *Illisible*, *Mal fermé*, *Non monté*), et la liste se tient à jour sans actualisation manuelle. Autour d'elle: une barre d'outils (*Nouveau disque..*, *Ajouter..*, *Monter*, *Démonter*, *Ouvrir*, *Enregistrer*, *Autres actions*, *Actualiser*, *Aide*, *Fenêtre principale*), une ligne de filtre et un volet de détails avec les boutons qui s'appliquent; un bouton inutilisable dit pourquoi dans son info-bulle et dans le volet, et la version du Microsoft Store, qui ne peut jamais monter, masque les commandes de montage au lieu de les griser. Un double-clic ou Entrée monte un disque au repos et ouvre le lecteur d'un disque monté - il ne démonte jamais; faites glisser des fichiers `.fdd` sur la liste pour les ajouter, ou un `.vhd`, `.vhdx` ou `.iso` pour monter une image après une confirmation. *Nouveau disque..* demande d'abord où le disque garde ses données: *Fichier sur un lecteur..* ouvre la page *Créer un disque* dans la fenêtre principale, *Partition dans l'espace libre..* la boîte de dialogue de partition du gestionnaire lui-même - une carte de l'espace libre de chaque disque GPT, la taille, le profil, l'étiquette et le nom (la version du Microsoft Store ne propose que le fichier). Pour un disque dans un fichier, *Exporter*, *Compacter*, *Agrandir*, *Copie scellée*, *Cloner*, *Changer le mot de passe*, *Formater* et *Détruire* ouvrent leur page de tâche dans la fenêtre principale avec le conteneur choisi; *Formater* et *Détruire* y gardent la confirmation à saisir. La ligne d'un [disque sur partition](#disques-sur-partition) dit *Partition non connectée* ou *Partition modifiée* quand il n'est plus là où il a été enregistré, propose *Image vers un fichier..* pour le copier dans un nouveau fichier `.fdd`, et il se supprime dans le gestionnaire lui-même: *Détruire* demande de saisir son nom et peut d'abord écraser la partition. *Adopter une partition..* (sous *Autres actions*, ou par un clic droit sur un espace vide) liste les partitions FileDO des disques de cet ordinateur qui ne sont pas dans la liste et ajoute celle qui est choisie sous un nom; la version du Store masque *Image vers un fichier* et *Adopter une partition*.

On l'ouvre par l'entrée **FileDO Disk Manager** du menu Démarrer (le programme d'installation l'ajoute; elle lance `filedo_win.exe --disks`), par le bouton **«Gestionnaire de disques»** en haut à droite de la fenêtre FileDO ou la première ligne de son groupe *Disques* (aussi **Ctrl+Shift+D**), ou avec `filedo_win.exe --disks`; son bouton **«Fenêtre principale»** ramène la fenêtre FileDO au premier plan. **F1** ouvre l'aide - ce que dit une ligne, le tableau des touches, des liens. À la première ouverture, une fenêtre de bienvenue explique ce qu'est un disque virtuel et dit: *Camouflé, pas chiffré: quiconque a ce fichier et FileDO peut le lire. Il s'ouvre sans mot de passe.* *Chiffré: il ne s'ouvre qu'avec son mot de passe.* Elle précise aussi que Windows demande l'accord d'un administrateur à chaque montage et démontage - et, pour un disque sur partition, aussi à chaque lecture; elle propose *Créer mon premier disque..*, *Ajouter un fichier .fdd que j'ai déjà..*, *Lire le guide sur le site* et *Pas maintenant*. Le tableau des touches et les images sont dans le [guide des disques virtuels](https://serzhyale.github.io/FileDO/fr/guides/virtual-disks.html#manager). Fermer le gestionnaire ne démonte jamais un disque.

### Disques sur partition

Guide : [Disques sur partition](https://serzhyale.github.io/FileDO/fr/guides/virtual-disks.html#partition).

Un disque virtuel peut aussi vivre dans une partition plutôt que dans un fichier. FileDO crée une nouvelle
partition GPT dans l'espace non alloué d'un disque et la remplit, entière, d'un seul conteneur; rien n'est
modifié hors de cet espace libre - FileDO ne convertit jamais une partition existante, ne la redimensionne
jamais et n'y écrit jamais. Disques GPT uniquement: les disques MBR, les disques dynamiques, les espaces de
stockage (Storage Spaces), les disques iSCSI, amovibles et USB sont refusés, et `vd disks` en donne la raison
pour chacun. Vous gagnez un disque qu'aucun système de fichiers hôte ne porte, auquel Windows ne donne pas de
lettre et qu'il ne propose pas de formater, avec son espace réservé; vous ne gagnez pas de vitesse.

```bash
# Tous les disques, leurs partitions et leur espace libre - chaque zone utilisable ou non, et pourquoi (sans droits d'administrateur)
filedo vd disks

# Un disque sur partition occupant toute une zone libre (la ligne create qu'affiche vd disks), nommé data
filedo vd new part disk:{GPT-GUID} size max at <offset> as data
filedo vd mount data

# Le copier dans un fichier .fdd ordinaire, lisible sans droits d'administrateur
filedo vd image data to D:\data.fdd

# Enregistrer une partition FileDO que ce PC ne connaît pas (un disque venu d'un autre PC)
filedo vd adopt fdpart:{GUID} as data

# Supprimer la partition: tapez le nom du disque pour confirmer; l'espace redevient non alloué
filedo vd destroy data
```

`<disk>` est `disk:{GUID}` ou le numéro qu'a affiché `vd disks`; `size` est `max` ou une taille comme `40G`
(arrondie vers le bas au MiB, 64 MiB au minimum). Le profil par défaut est `fast`; `plain`, `vault` et `ram`
fonctionnent aussi. Le premier montage formate le volume en NTFS. Un disque sur partition se désigne par son
nom ou par son localisateur `fdpart:{GUID}`, jamais par un chemin; `mount`, `unmount`, `save`, `info`,
`verify`, `export`, `pass`, `seal`, `clone`, `vd auto` et le gardien d'arrêt fonctionnent comme pour un
fichier, `compact` et `grow` non (sa taille est fixe), et le partage par Fast Media Sorter est refusé pour
l'instant. `vd forget` retire le nom et laisse la partition sur son disque; `vd destroy .. wipe` écrase la
partition avant de la supprimer. Un disque refusé se termine avec le code 22, un consentement refusé avec le
code 23, et une disposition modifiée depuis la liste avec le code 14 - sans que rien ne soit modifié.

- **Le consentement administrateur pour chaque lecture, pas seulement pour monter.** Une partition ne s'ouvre
  pas sans droits d'administrateur, donc `info`, `verify`, `export`, `pass`, `seal`, `clone` et `vd image`
  demandent eux aussi le consentement à Windows. `vd image` lève ce besoin: le fichier qu'il écrit est un
  `.fdd` ordinaire que chaque chemin de lecture ouvre sans droits d'administrateur.
- **Pas plus rapide qu'un disque fichier.** Mesuré de bout en bout sur un disque NVMe, un disque sur partition
  était plus lent qu'un fichier `.fdd` sur NTFS. Choisissez-le pour l'espace fixe et séparé, pas pour la
  vitesse.
- **`fast` écrase l'espace libre, `plain` et `vault` non.** Ce que l'espace libre contenait avant reste dans
  les clusters inutilisés d'un disque sur partition `plain` ou `vault` jusqu'à ce que le volume écrive
  par-dessus; `fast` écrase toute la partition à sa création.
- **La Gestion des disques de Windows (`diskmgmt.msc`) affiche toujours la partition et peut la supprimer.**
  La supprimer là supprime le disque qu'elle contient, sans question sur son contenu. Le moyen sûr est le
  `vd destroy` de FileDO: il refuse un disque monté, demande de taper le nom du disque et ne supprime qu'une
  partition dont il a prouvé qu'elle appartient à FileDO.
- **Les disques sur partition ne sont pas disponibles dans la version du Microsoft Store.** Là, `vd disks` le
  dit et chaque commande de partition se termine avec le code 22; utilisez le programme d'installation ou la
  version portable de GitHub.

---

## Fonctionnalités Clés

### **Détection de Fausse Capacité**
- **Test de 100 fichiers** avec 1% de capacité chacun
- **Vérification positionnelle aléatoire** - chaque fichier vérifié à des positions aléatoires uniques
- **Protection contre les contrefaçons sophistiquées** - bat les contrôleurs qui préservent les données à des positions prévisibles
- **Motifs lisibles** - utilise `ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789` pour une détection facile de la corruption
- **Sondage rapide brut** (`probe`) - 32 marqueurs par accès LBA direct, terminé en ~1 min (Admin requis)

### **Test de Performance**
- Mesure de la vitesse réelle de lecture/écriture
- Streaming optimisé pour les gros fichiers
- Suivi du progrès avec calcul ETA
- Tailles de fichiers configurables (1MB à 10GB)

### **Gestion des Doublons de Fichiers**
- **Détection de doublons intégrée** - intégrée dans l'application principale
- **Multiples modes de sélection** (plus ancien/plus récent selon la date de création, alphabétique)
- **Actions flexibles** (supprimer/déplacer les doublons) - chaque fichier fait l'objet d'une question, sauf avec `-y` (ou `--yes`) ; une exécution sans console et sans `-y` est refusée avant de toucher quoi que ce soit
- **Regroupement par SHA-256 et comparaison octet par octet avec la copie conservée** juste avant chaque suppression ou déplacement ; un hachage, en cache ou frais, n'est jamais la seule preuve, et un déplacement ne remplace jamais un fichier existant, y compris vers un autre disque
- **Liens physiques et second nom du même fichier** ne comptent jamais comme doublons ; la racine d'un disque ou d'un partage, Windows, Program Files et le TEMP système exigent une confirmation tapée même avec `-y`, et une analyse ignore Windows et Program Files sauf si elle commence à l'intérieur
- **Mise en cache des hachages** pour des rescans plus rapides - le cache (`hash_cache.json`) se trouve dans `%LOCALAPPDATA%\FileDO\state\`, et un hachage en cache ne sert que tant que la taille, la date de modification, l'identifiant du fichier et le change time du fichier sont inchangés
- **Sauvegarde/chargement des listes de doublons** pour le traitement par lots
- **Architecture modulaire** avec le package fileduplicates dédié

### **Opérations de copie**
- **Grands transferts reprenables (`--resume`)** - mode facultatif pour les fichiers de 16 Mo ou plus : conserve les points de reprise locaux et les fichiers temporaires `.filedo-partial` pendant 7 jours, vérifie l'identité de la source avant de reprendre et préserve le non-remplacement
- **Copies instantanées sur Dev Drive et ReFS** (Windows 11 24H2 et plus récent) : un fichier de plus de 16 Mo qu’un simple `copy`, `fastcopy` ou `maxcopy` écrit au sein d’un même volume partage ses données avec l’original et n’occupe pas de place en plus. Ce n’est pas une copie de sécurité - gardez celle-ci sur un autre disque.

### **Fonctionnalités de Sécurité**
- **Effacement de l'espace libre et de fichiers isolés** pour compliquer la récupération (sans garantie sur les SSD et les disques à copie sur écriture)
- **Opérations de remplissage** avec gestion optimisée des buffers
- **Traitement par lots** pour multiples cibles
- **Historique d'opérations complet** avec journalisation JSON
- **Interruption contextuelle** - support d'annulation gracieuse

---

## Référence des Commandes

### Types de Cibles (Auto-détection)
| Motif | Type | Exemple |
|-------|------|---------|
| `C:`, `D:` | Périphérique | `filedo C: test` |
| `C:\folder` | Dossier | `filedo C:\temp speed 100` |
| `\\server\share` | Réseau | `filedo \\nas\backup test` |
| `file.txt` | Fichier | `filedo document.pdf info` |

Pour `list`, `sizes`, `hash`, `text-info` et `wait`, une lettre seule (`D`) désigne un lecteur (`D:\`), alors que `copy` et `compare` la traitent comme un nom de dossier ; passez `D:\Folder` ou `.\a` pour viser un dossier local.

### Opérations

<!-- BEGIN GENERATED: command-reference -->

_Généré depuis la base des commandes (`catalog/`) ; après une modification, lancez `packaging/write-readme-commands.ps1`._

**Vérifier et inspecter**

| Commande | Ce qu'elle fait | S'applique à | Paramètres | Sécurité | Exemple |
|---|---|---|---|---|---|
| `info` (aussi `i`, `short`, `s`, `health`) | Affiche la taille, l'espace libre et le système de fichiers d'un lecteur, d'un dossier ou d'un fichier. Ne change rien. | Lecteur, Dossier, Fichier, Partage réseau | `--items-from`; `--only`; `--allow-missing`; `--hash` (`sha256`, `sha384`, `sha512`, `sha1`, `md5`, `crc32`) - par défaut sha256; `--text`; `--acl`; `--also`; `short`; `health` | Lecture seule | `filedo D: info` |
| `check` | Lit des parties de chaque fichier pour trouver ceux qui sont illisibles ou anormalement lents. Les marque comme endommagés. | Dossier, Fichier, Lecteur, Partage réseau | `--mode` (`quick`, `balanced`, `deep`, `full`) - par défaut quick; `--threshold` (>= 1 s); `--max-seconds` (>= 1 s); `--workers` (1..64); `--buf-kb` (4..65536 KB); `--reset`; `--report` (`csv`, `json`); `--report-file` | Lecture seule | `filedo check D:\Data --mode deep` |
| `list` (aussi `ls`) | Liste les fichiers par motif, âge et taille avec le total complet. Ne modifie rien. | Dossier, Lecteur, Partage réseau | `--items-from`; `--queries-from`; `--full-walk`; `--name`; `--newer`; `--older`; `--min-size` (>= 0B bytes); `--max-size` (>= 1B bytes); `--sort` (`name`, `size`, `mtime`) - par défaut name; `--asc`; `--desc`; `--limit` (>= 1 items); `--depth` (>= 1 levels); `--type` (`file`, `dir`, `all`) - par défaut file; `--dirs`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--links`; `--exclude-path`; `--summary-only`; `--hash` (`sha256`, `sha384`, `sha512`, `sha1`, `md5`, `crc32`); `--fingerprint`; `--exclude-hidden`; `--gitignore`; `--recursive` | Lecture seule | `filedo list D:\Photos --newer 7d --sort size` |
| `sizes` (aussi `size`, `du`) | Additionne les tailles et nombres de fichiers des sous-dossiers, du plus grand au plus petit. Ne modifie rien. | Dossier, Lecteur, Partage réseau | `--full-walk`; `--depth` (>= 1 levels); `--limit` (>= 1 items) | Lecture seule | `filedo sizes D:\Data --depth 2 --limit 10` |
| `exists` | Dire si des fichiers et des dossiers existent. | Fichier, Dossier | `--items-from`; `--resolve` | Lecture seule | `filedo exists C:\Windows D:\Data\report.xlsx --json` |
| `holders` | Nommer les programmes qui retiennent un fichier ou les fichiers d'un dossier. | Fichier, Dossier |  | Lecture seule | `filedo holders D:\Data\report.xlsx --json` |
| `hash` (aussi `checksum`) | Calcule des sommes SHA-256, SHA-384, SHA-512, SHA-1, MD5 ou CRC32, compare à une valeur ou une liste, ou écrit une liste. | Fichier, Dossier, Partage réseau | `--expect-from`; `--eol` (`lf`); `--algo` (`sha256`, `sha384`, `sha512`, `sha1`, `md5`, `crc32`) - par défaut sha256; `--expect`; `--write`; `--check`; `--exclude-dir`; `--exclude-file`; `--items-from`; `--skip-online-only` | Lecture seule | `filedo hash --items-from items.txt --write checksums.sha256` |
| `text-info` (aussi `textinfo`, `tinfo`) | Indique l'encodage, le BOM, les fins de ligne et les caractères cassés. Ne modifie rien. | Fichier, Dossier | `--name`; `--depth` (>= 1 levels); `--only-mixed`; `--only-issues`; `--include-binary`; `--include-git`; `--limit` (>= 1 items); `--encoding`; `--skip-online-only` | Lecture seule | `filedo text-info D:\Work --only-issues` |
| `read-text` (aussi `readtext`, `rtext`) | Lit un fichier texte ou une plage de lignes en UTF-8, indique son encodage, son BOM et ses fins de ligne et refuse les fichiers binaires ou trop volumineux (lecture seule). | Fichier | `--lines`; `--head` (>= 1 lines); `--tail` (>= 1 lines); `--encoding`; `--offset`; `--length`; `--base64`; `--keep-eol`; `--only` (`text`, `lines`); `--items-from`; `--if-exists`; `--include-stat`; `--from-dir`; `--name`; `--exclude-dir`; `--exclude-file`; `--exclude-hidden`; `--depth` (>= 0 levels); `--max-file-bytes`; `--compact`; `--max-line-chars` (>= 1); `--include-line`; `--exclude-line`; `--regex`; `--ignore-case` | Lecture seule | `filedo read-text notes.txt --lines 10-20 --json` |
| `find-text` (aussi `search-text`, `findtext`, `ftext`) | Recherche de texte littéral ou regex .NET dans une arborescence avec détection d'encodage, filtres, événements en direct, arrêt coopératif et export de la liste des fichiers (lecture seule). | Dossier, Fichier | `--pattern`; `--context` (0..1000 items); `--before` (0..1000 items); `--after` (0..1000 items); `--regex`; `--ignore-case`; `--multiline`; `--type`; `--name`; `--exclude`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--depth` (>= 0 levels); `--min-size`; `--max-size`; `--newer`; `--older`; `--encoding`; `--max-matches` (>= 0 items); `--compact`; `--max-line-chars` (>= 1); `--exclude-line`; `--max-file-bytes`; `--files-only`; `--count`; `--only-matching`; `--offset` (>= 0 items); `--binary`; `--in-archive`; `--gitignore`; `--include-git`; `--list-out`; `--overwrite`; `--skip-online-only` | Lecture seule | `filedo find-text D:\Work --pattern "TODO" --name *.go --files-only --json` |
| `speed` | Mesure la vitesse d'écriture et de lecture d'un lecteur ou d'un dossier avec un fichier temporaire, supprimé ensuite. | Lecteur, Dossier, Partage réseau | `size` (1MB..10GB MB) - par défaut 100MB; `max`; `nodel`; `short` | Réversible | `filedo E: speed 100` |
| `fill verify` (aussi `f v`) | Vérifie les fichiers de test de remplissage FileDO. | Lecteur, Dossier, Partage réseau |  | Lecture seule | `filedo E: fill verify` |
| `checkup` | Vérifier un lecteur en une fois (informations et compteurs de santé, vitesse, test de fausse capacité) avec un seul verdict : Trustworthy, Fake capacity, Worn or failing ou Could not verify. | Lecteur | `quick\|full` (`quick`, `full`) - par défaut quick; `report <file>` | Réversible | `filedo checkup E:` |
| `test` | Vérifie qu'un lecteur contient vraiment ce qu'il annonce, pour repérer les fausses clés USB et cartes. Avec del, nettoie ensuite. | Lecteur, Dossier, Partage réseau | `count` (1..1000000 files) - par défaut 100; `del` | Réversible | `filedo F: test del` |
| `probe` | Un contrôle d'une minute de la vraie taille d'un disque, directement sur le disque. Nécessite l'administrateur. | Lecteur | `fix` | Définitif, Droits administrateur requis, Confirmation requise | `filedo D: probe` |
| `recover` (aussi `repair`) | Répare un lecteur que Windows ne lit plus correctement (chkdsk, puis formatage rapide si besoin). Nécessite l'administrateur. | Lecteur | `format` | Définitif, Droits administrateur requis, Confirmation requise | `filedo D: recover` |
| `data validate` | Valider un fichier JSON, JSONL, XML, INI ou CSV et signaler les erreurs de syntaxe ou lignes JSONL endommagées avec leurs numéros (lecture seule). | Fichier | `--format` (`json`, `jsonl`, `xml`, `ini`, `csv`); `--encoding`; `--delimiter`; `--no-header` | Lecture seule | `filedo data validate D:\Logs\events.jsonl --json` |
| `data get` | Lire un champ, un élément de tableau, un attribut/texte XML ou une clé INI par chemin, en listant les clés voisines si absent (lecture seule). | Fichier | `--format` (`json`, `jsonl`, `xml`, `ini`, `csv`); `--encoding`; `--delimiter`; `--no-header` | Lecture seule | `filedo data get D:\App\config.json app.ports[0] --json` |
| `data query` | Interroger des lignes structurées avec filtres, colonnes, tri, limite, tail ou comptage en tolérant les lignes JSONL endommagées (lecture seule). | Fichier | `--path`; `--where`; `--columns`; `--sort`; `--limit` (>= 0 items) - par défaut 100; `--all`; `--tail` (>= 1 items); `--count`; `--format` (`json`, `jsonl`, `xml`, `ini`, `csv`); `--encoding`; `--delimiter`; `--no-header` | Lecture seule | `filedo data query D:\Logs\events.jsonl --where "level = error" --columns ts,msg --tail 20 --json` |

**Ranger et nettoyer**

| Commande | Ce qu'elle fait | S'applique à | Paramètres | Sécurité | Exemple |
|---|---|---|---|---|---|
| `compare` (aussi `cmp`) | Compare deux dossiers et montre ce qui manque ou diffère. Une règle facultative supprime les fichiers identiques. | Fichier, Dossier, Partage réseau | `--strict`; `--by-hash`; `--skip-online-only`; `del` (`source`, `target`, `old`, `new`, `small`, `big`); `side` (`source`, `target`); `--allow-mismatch`; `--no-report`; `--sync-plan`; `--quick`; `--recurse` | Partiellement réversible, Confirmation requise | `filedo compare D:\Source E:\Target --strict` |
| `check-duplicates` (aussi `cd`, `duplicate`) | Trouve les copies identiques de fichiers d'après leur contenu. Peut en garder une et supprimer ou déplacer les autres. | Dossier, Lecteur, Partage réseau | `action` (`list`, `delete`, `move`, `archive-del`) - par défaut list; `move-dir`; `from list`; `from plan`; `--require-unchanged`; `--skip-online-only`; `old\|new\|abc\|xyz` (`old`, `new`, `abc`, `xyz`) - par défaut old | Partiellement réversible, Confirmation requise | `filedo D:\Photos cd` |
| `delete` (aussi `del`, `rm`) | Envoie des fichiers, dossiers ou motifs vers la Corbeille avec un numéro d'annulation. | Fichier, Dossier, Masque de fichiers | `--items-from`; `--empty-only`; `--allow-missing`; `--contents-only` | Réversible, Confirmation requise | `filedo delete D:\Temp\old.log` |
| `prune` (aussi `retention`) | Prévisualiser puis appliquer des règles d'âge, de nombre récent et de taille maximale à un dossier. | Dossier | `--older`; `--keep-newest` (>= 0 items); `--max-files` (>= 0 items); `--max-size`; `--sort` (`mtime`, `name`) - par défaut mtime; `--units`; `--dated-only`; `--exclude`; `--pin`; `--depth` (>= 1 levels); `--apply` | Réversible | `filedo prune D:\Cache --older 14d --keep-newest 10` |
| `mkdir` (aussi `md`) | Crée un ou plusieurs dossiers avec leurs parents; renvoie 0 s'ils existent déjà, refuse les fichiers et cibles protégées. | Dossier | `--items-from` | Réversible | `filedo mkdir .\a\b\c --json` |
| `link` | Créer une jonction ou un lien symbolique vers un dossier ou un fichier ; undo ne supprime que le lien. | Dossier, Fichier, Partage réseau | `--symlink`; `--junction` | Réversible | `filedo link .\shortcut D:\Projects --json` |
| `attrib` (aussi `attr`) | Active ou retire les attributs lecture seule, caché, système et archive sur des fichiers, dossiers et masques ; undo rétablit les anciens attributs. | Fichier, Dossier, Masque de fichiers | `--recurse` | Réversible | `filedo attrib .\docs\*.txt +r --recurse --json` |
| `touch` | Définit les dates de modification, de création et d'accès de fichiers et dossiers à une date ou aux dates d'un autre fichier ; undo les rétablit. | Fichier, Dossier, Masque de fichiers | `--date`; `--from`; `--modified`; `--created`; `--accessed`; `--all`; `--recurse`; `--create` | Réversible | `filedo touch .\report.pdf --date "2026-12-17 09:30" --json` |
| `unblock` | Retirer la marque que Windows pose sur les fichiers téléchargés ; contenu, dates et attributs restent, et l’annulation remet la marque. | Fichier, Dossier, Masque de fichiers | `--recurse` | Réversible | `filedo unblock .\tools\*.exe --recurse --dry-run --json` |
| `undo` | Liste les opérations annulables ou restaure une opération sans écraser de fichiers plus récents. | Aucune cible | `list`; `--limit` (>= 1 runs) - par défaut 20; `--all`; `run-id` (>= 1) | Réversible | `filedo undo list` |
| `select` | Filtre les fichiers par motif, âge, taille et profondeur puis applique --then. | Dossier, Lecteur, Partage réseau | `--name`; `--newer`; `--older`; `--min-size` (>= 0B bytes); `--max-size` (>= 1B bytes); `--sort` (`name`, `size`, `mtime`) - par défaut name; `--asc`; `--desc`; `--limit` (>= 1 items); `--depth` (>= 1 levels); `--strict`; `--detail-file`; `--overwrite`; `--then` (`archive`, `copy`, `move`, `delete`, `hash`, `replace-text`, `read-text`, `text-info`) | Partiellement réversible, Confirmation requise | `filedo select D:\Logs --older 30d --then delete --dry-run` |
| `clean` (aussi `cln`, `c`) | Supprime les fichiers de test laissés par FileDO (FILL_ et speedtest_). Demande d'abord. | Lecteur, Dossier, Partage réseau |  | Définitif, Confirmation requise | `filedo E: clean` |

**Copier et déplacer**

| Commande | Ce qu'elle fait | S'applique à | Paramètres | Sécurité | Exemple |
|---|---|---|---|---|---|
| `copy` (aussi `cp`) | Copie fichiers et dossiers. Règle la vitesse seul et passe en mode doux si un lecteur donne des erreurs. Une copie de plusieurs éléments indique une liste des conflits et une liste des échecs (clashList, failedList) à relancer avec --items-from. | Fichier, Dossier, Partage réseau | `replace`; `--precount`; `--keep-empty-dirs`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--map-from`; `--create-parents`; `--verify-sha256`; `--items-from`; `--keep-folder-dates`; `--keep-tree`; `--base-root`; `--into`; `--to` | Réversible | `filedo copy D:\Source E:\Target` |
| `fastcopy` (aussi `fcopy`, `fc`) | Copie rapidement de grandes quantités de données, beaucoup de fichiers à la fois. | Fichier, Dossier, Partage réseau | `replace`; `--precount`; `--keep-empty-dirs`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--items-from`; `--keep-folder-dates`; `--keep-tree`; `--base-root` | Réversible | `filedo fastcopy D:\Source E:\Target` |
| `synccopy` (aussi `scopy`, `sc`) | Une copie lente et soignée, sans cache : elle montre la vraie vitesse des lecteurs. | Fichier, Dossier, Partage réseau | `replace`; `--precount`; `--keep-empty-dirs`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--items-from`; `--keep-folder-dates`; `--keep-tree`; `--base-root` | Réversible | `filedo synccopy D:\Source E:\Target` |
| `balanced` (aussi `bcopy`, `bc`) | Copie entre disques durs avec quatre threads et de grands tampons. | Fichier, Dossier, Partage réseau | `replace`; `--precount`; `--keep-empty-dirs`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--items-from`; `--keep-folder-dates`; `--keep-tree`; `--base-root` | Réversible | `filedo balanced D:\Source E:\Target` |
| `maxcopy` (aussi `mcopy`, `max`, `turbo`) | La copie la plus rapide et la plus gourmande : 16 threads, tampons de 128 Mo. | Fichier, Dossier, Partage réseau | `replace`; `--precount`; `--keep-empty-dirs`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--items-from`; `--keep-folder-dates`; `--keep-tree`; `--base-root` | Réversible | `filedo maxcopy D:\Source E:\Target` |
| `smartcopy` (aussi `smart`, `auto`) | Examine d'abord les lecteurs, puis choisit la meilleure façon de copier. | Fichier, Dossier, Partage réseau | `replace`; `--precount`; `--keep-empty-dirs`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--items-from`; `--keep-folder-dates`; `--keep-tree`; `--base-root` | Réversible | `filedo smartcopy D:\Source E:\Target` |
| `safecopy` (aussi `safe`, `rescue`, `damaged`) | Une copie douce pour les lecteurs endommagés. Ignore les fichiers illisibles et les consigne dans une liste. | Fichier, Dossier, Partage réseau | `replace`; `--precount`; `--keep-empty-dirs`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--items-from`; `--keep-folder-dates`; `--keep-tree`; `--base-root` | Réversible | `filedo safecopy D:\Source E:\Target` |
| `offload` | Copie ou fusionne une source, vérifie le SHA-256 par relecture et recycle les sources. | Fichier, Dossier, Partage réseau | `to`; `--strategy` (`auto`, `balanced`, `fast`, `sync`, `max`, `safe`, `rescue`) - par défaut auto; `--reclaim`; `--keep-empty-dirs` | Réversible, Confirmation requise | `filedo offload D:\Inbox E:\Archive --reclaim` |
| `mirror` | Synchronise un dossier vers la destination avec protection source vide et annulation. | Dossier, Partage réseau | `to`; `--strategy` (`auto`, `balanced`, `fast`, `sync`, `max`, `safe`, `rescue`) - par défaut auto; `--prune`; `--verify`; `--by-hash`; `--allow-empty-source`; `--keep-empty-dirs` | Partiellement réversible, Confirmation requise | `filedo mirror D:\Work E:\Mirror --verify` |
| `split` | Découper un gros fichier en parties numérotées de la taille choisie, avec une liste de sommes de contrôle ; l'original reste intact. | Fichier, Dossier, Partage réseau | `--size`; `--no-checksum` | Réversible | `filedo split D:\Video\movie.mkv E:\ --size fat32 --json` |
| `combine` | Réunir les parties numérotées en un fichier identique à l'original, vérifié avec la liste de sommes de contrôle ; les parties restent intactes. | Fichier, Dossier, Partage réseau |  | Réversible | `filedo combine E:\movie.mkv.001 D:\Video --json` |
| `move` (aussi `mv`) | Déplace des fichiers ou dossiers avec un numéro d'annulation et remplacement sûr en option. | Fichier, Dossier, Masque de fichiers | `--replace`; `--map-from`; `--create-parents`; `--verify-sha256`; `--items-from`; `--keep-folder-dates`; `--exact` | Réversible, Confirmation requise | `filedo move D:\Inbox\a.txt D:\Archive` |
| `rehash` (aussi `re-hash`) | Réécrit les fichiers sur place avec un nouveau SHA-256 et une petite variation de taille. | Fichier, Dossier |  | Partiellement réversible | `filedo rehash D:\Photos` |

**Remplir et effacer**

| Commande | Ce qu'elle fait | S'applique à | Paramètres | Sécurité | Exemple |
|---|---|---|---|---|---|
| `wipe` (aussi `w`) | Écrase et supprime des fichiers ou vide des dossiers. Saisissez WIPE une seule fois pour une sélection. Les éléments protégés sont refusés. | Dossier, Fichier, Partage réseau | `--items-from` | Définitif, Confirmation requise | `filedo wipe --items-from items.txt --dry-run` |
| `fill` (aussi `f`) | Remplit l'espace libre de fichiers de test jusqu'au bout. Avec del, les supprime ensuite, ce qui écrase l'espace libre. | Lecteur, Dossier, Partage réseau | `size` (1MB..10GB MB) - par défaut 100MB; `del` | Réversible | `filedo E: fill 1000 del` |

**Protéger et sauvegarder**

| Commande | Ce qu'elle fait | S'applique à | Paramètres | Sécurité | Exemple |
|---|---|---|---|---|---|
| `backup` (aussi `-backup`) | Range un dossier, un lecteur ou un partage dans un zip nommé source-date-heure, par exemple Photos-2611171652.zip ; le zip peut aussi s'appeler .apk, .apks, .aab, .jar, .msix ou .appx. | Dossier, Lecteur, Partage réseau | `to`; `level` (0..9); `sec`; `root`; `--include-root`; `skip-links`; `gen` (1..999 generations); `keep-days` (1..999 days); `keep-monthly`; `stem`; `--exclude-dir`; `--exclude-file`; `--hash` | Réversible | `filedo backup D:\Photos to E:\Backups level 6` |
| `backup verify` | Vérifie une sauvegarde enregistrée (zip ou scellée) à la demande sans la décompresser ni la modifier. | Fichier, Conteneur sécurisé (.fd-sec) |  | Lecture seule | `filedo backup verify E:\Backups\Photos.zip` |
| `backup set` | Garde une liste nommée de dossiers et de fichiers venant de plusieurs endroits, les réunit dans une archive et les remet à leur place. | Aucune cible |  | Partiellement réversible | `filedo backup set create work --add D:\Projects --add C:\Users\me\Documents --exclude-path state` |
| `archive` (aussi `pack`) | Crée une archive zip (.zip, .apk, .apks, .aab, .jar, .msix ou .appx) ou .fd-sec vérifiée et supprime les sources après contrôle. | Fichier, Dossier, Masque de fichiers | `to`; `mode`; `mtime`; `level` (0..9); `gen` (1..999 generations); `keep-days` (1..999 days); `keep-monthly`; `stem`; `sec`; `keep-zip`; `verify`; `del`; `wipe`; `skip-links`; `--items-from`; `--hash` | Partiellement réversible, Confirmation requise | `filedo archive D:\Logs to E:\Archives\logs.zip verify del` |
| `archive list` | Liste les entrées d'une archive zip (.zip, .apk, .apks, .aab, .jar, .msix, .appx), .7z, .rar, .cbr ou .tar.gz avec leurs tailles et leur somme de contrôle ; l'archive n'est pas modifiée. | Fichier | `--hash` (`sha256`, `sha384`, `sha512`, `sha1`, `md5`, `crc32`) - par défaut sha256; `--read-entry`; `--ignore-case`; `--encoding` | Lecture seule | `filedo archive list E:\Builds\app.apks` |
| `archive extract` | Extrait une entrée, une sélection ou toute une archive zip (.zip, .apk, .apks, .aab, .jar, .msix, .appx), .7z, .rar, .cbr ou .tar.gz et vérifie chaque entrée. | Fichier | `--reject-links`; `--max-ratio` (>= 1); `--ignore-case`; `--entry`; `--out`; `to`; `--entries-from`; `--replace`; `--text`; `--encoding`; `--base64` | Partiellement réversible | `filedo archive extract E:\Builds\app.apks --entry base.apk --out D:\Work\base.apk` |
| `archive test` | Teste une archive zip (.zip, .apk, .apks, .aab, .jar, .msix, .appx), .7z, .rar ou .cbr : lit chaque entrée et vérifie sa taille et sa somme de contrôle. | Fichier |  | Lecture seule | `filedo archive test E:\Builds\app.apks` |
| `archive add` | Ajoute des fichiers à une archive zip existante (aussi .apk, .apks, .aab, .jar, .msix, .appx) dans l'ordre donné, un dossier avec tout son contenu ; les autres entrées gardent leurs octets stockés. | Fichier, Dossier | `--name-in-archive`; `--replace`; `--create`; `--names-from`; `--from`; `--entry`; `--entries-from`; `--stdin` | Définitif | `filedo archive add E:\Builds\app.apks D:\Work\extra.apk D:\Work\notes.txt` |
| `restore` (aussi `-restore`) | Décompresse une sauvegarde FileDO (zip ou scellée) et reconstruit le dossier. | Fichier, Conteneur sécurisé (.fd-sec), Dossier | `to`; `suffix`; `del`; `into-existing` | Réversible | `filedo restore E:\Backups\Photos.zip to D:\Restored` |
| `secure` | Place les fichiers ou dossiers dans des conteneurs .fd-sec individuels protégés par mot de passe. | Fichier, Dossier, Masque de fichiers | `to`; `rename`; `suite2`; `del`; `wipe`; `--items-from` | Partiellement réversible, Confirmation requise | `filedo secure --items-from items.txt pe:MY_PASS` |
| `unsecure` | Sort un fichier ou un dossier d'un conteneur .fd-sec, avec le mot de passe. | Conteneur sécurisé (.fd-sec), Masque de fichiers, Dossier | `here`; `to`; `rename`; `start`; `del` | Réversible | `filedo secret.txt.fd-sec unsecure pe:MY_PASS` |
| `reveal` | Ouvre un fichier d'un conteneur .fd-sec dans son programme, depuis une copie temporaire en lecture seule supprimée ensuite. | Conteneur sécurisé (.fd-sec) | `-rw` | Réversible | `filedo holiday.fd-sec reveal` |
| `fdsec info` (aussi `fds info`) | Montre les caractéristiques d'un conteneur .fd-sec. Le mot de passe est nécessaire. | Conteneur sécurisé (.fd-sec) |  | Lecture seule | `filedo fdsec info c.fd-sec pe:MY_PASS` |
| `fdsec verify` (aussi `fds verify`) | Vérifie qu'un conteneur .fd-sec est complet et inchangé. Le mot de passe est nécessaire. | Conteneur sécurisé (.fd-sec) |  | Lecture seule | `filedo fdsec verify c.fd-sec pe:MY_PASS` |
| `fdsec list` (aussi `fds list`) | Lister les entrées d'un conteneur avec tailles et dates, sans rien écrire. | Conteneur sécurisé (.fd-sec) |  | Lecture seule | `filedo fdsec list c.fd-sec pe:MY_PASS` |
| `fdsec extract` (aussi `fds extract`) | Extraire des entrées choisies vers un dossier ou un dossier temporaire supprimé ensuite. | Conteneur sécurisé (.fd-sec), Dossier | `to`; `--temp`; `--entry`; `--entries-from` | Réversible | `filedo fdsec extract c.fd-sec to D:\out --entry docs/a.txt pe:MY_PASS` |

**Disques virtuels**

| Commande | Ce qu'elle fait | S'applique à | Paramètres | Sécurité | Exemple |
|---|---|---|---|---|---|
| `eject` | Retirer un lecteur USB en toute sécurité ; si Windows le garde, nommer les programmes qui l'utilisent encore. | Lecteur |  | Réversible | `filedo eject E: --retry-locked 30s --json` |
| `vd new` (aussi `create`) | Crée un nouveau conteneur .fdd ou une partition. | Disque virtuel (.fdd), Partition GPT | `size`; `profile` (`plain`, `fast`, `ram`, `vault`) - par défaut plain | Réversible | `filedo vd new` |
| `vd mount` (aussi `mnt`, `attach`) | Monte un conteneur .fdd comme lettre de lecteur. | Disque virtuel (.fdd) | `as`; `ro`; `norepair` | Réversible, Droits administrateur requis | `filedo vd mount` |
| `vd run` | Monte un conteneur .fdd, exécute des commandes avec {root}/{drive}, sauvegarde et démonte. | Disque virtuel (.fdd) | `as`; `ro`; `rw`; `nosave`; `verify`; `--unmount-retry` (>= 0s duration) - par défaut 5s; `norepair` | Partiellement réversible, Droits administrateur requis | `filedo vd run` |
| `vd unmount` (aussi `umount`, `detach`) | Démonte un disque virtuel monté. | Disque virtuel (.fdd), Lecteur | `nosave`; `force` | Réversible, Droits administrateur requis, Confirmation requise | `filedo vd unmount` |
| `vd info` (aussi `i`) | Affiche les métadonnées d'en-tête d'un conteneur .fdd. | Disque virtuel (.fdd) |  | Lecture seule | `filedo vd info` |
| `vd verify` (aussi `vfy`) | Vérifie la structure et l'intégrité du conteneur. | Disque virtuel (.fdd) |  | Lecture seule | `filedo vd verify` |
| `vd export` (aussi `extract`, `ext`) | Exporte l'image brute du volume d'un disque virtuel. | Disque virtuel (.fdd), Fichier | `format` (`raw`, `vhd`) | Réversible | `filedo vd export` |
| `vd save` | Enregistre les blocs modifiés d'un disque RAM dans son conteneur. | Disque virtuel (.fdd), Lecteur |  | Réversible | `filedo vd save` |
| `vd compact` (aussi `shrink`) | Compacte un conteneur .fdd pour libérer l'espace inutilisé. | Disque virtuel (.fdd) |  | Réversible | `filedo vd compact` |
| `vd grow` (aussi `resize`) | Augmente la taille logique d'un conteneur .fdd. | Disque virtuel (.fdd) | `size` | Réversible | `filedo vd grow` |
| `vd format` | Formate le volume à l'intérieur d'un conteneur virtuel. | Disque virtuel (.fdd) | `fs` (`ntfs`, `exfat`) - par défaut ntfs; `force`; `label` | Définitif, Droits administrateur requis, Confirmation requise | `filedo vd format` |
| `vd chkdsk` | Vérifie ou répare le système de fichiers d'un disque virtuel. | Disque virtuel (.fdd) | `fix`; `force` | Partiellement réversible, Droits administrateur requis | `filedo vd chkdsk` |
| `vd seal` | Scelle un disque virtuel dans une copie protégée. | Disque virtuel (.fdd) | `nopass` | Réversible | `filedo vd seal` |
| `vd clone` | Clone un disque virtuel avec un nouvel identifiant. | Disque virtuel (.fdd) | `nopass` | Réversible | `filedo vd clone` |
| `vd pass` | Modifie le mot de passe ou la clé d'un disque virtuel. | Disque virtuel (.fdd) | `new` | Réversible | `filedo vd pass` |
| `vd destroy` (aussi `erase`) | Détruit définitivement un conteneur ou une partition. | Disque virtuel (.fdd), Partition GPT | `force`; `wipe` | Définitif, Confirmation requise | `filedo vd destroy` |
| `vd list` (aussi `ls`) | Liste les conteneurs de disques virtuels enregistrés. | Aucune cible |  | Lecture seule | `filedo vd list` |
| `vd status` | Affiche les disques montés, l'état du transport et de la garde. | Aucune cible |  | Lecture seule | `filedo vd status` |
| `vd add` | Enregistre un conteneur .fdd existant sous un nom. | Disque virtuel (.fdd) | `as` | Réversible | `filedo vd add` |
| `vd forget` | Retire un conteneur du registre sans supprimer le fichier. | Disque virtuel (.fdd) |  | Réversible | `filedo vd forget` |
| `vd auto` | Active ou désactive le montage automatique à l'ouverture de session. | Disque virtuel (.fdd) | `trigger` (`logon`) | Réversible | `filedo vd auto` |
| `vd share` | Configure le partage d'un disque virtuel via FMS pour Windows. | Disque virtuel (.fdd) | `state` (`on`, `off`); `ro`; `as` | Réversible | `filedo vd share` |
| `vd open` | Ouvre un disque virtuel partagé dans FMS pour Windows. | Disque virtuel (.fdd) |  | Réversible | `filedo vd open` |
| `vd close` | Ferme un disque virtuel partagé dans FMS pour Windows. | Disque virtuel (.fdd) | `force` | Réversible | `filedo vd close` |
| `vd autostart` | Bascule le démarrage automatique du disque partagé dans FMS. | Disque virtuel (.fdd) | `state` (`on`, `off`) | Réversible | `filedo vd autostart` |
| `vd stop` | Arrête les serveurs de blocs inactifs lorsqu'aucun disque n'est monté. | Aucune cible |  | Réversible | `filedo vd stop` |
| `vd autorepair` | Lire ou définir les réglages de réparation automatique des disques virtuels. | Aucune cible | `status`; `mount` (`on`, `off`) - par défaut on; `sight` (`on`, `off`) - par défaut off | Réversible | `filedo vd autorepair mount off` |
| `vd disks` | Liste les disques physiques et l'espace GPT libre. | Aucune cible |  | Lecture seule | `filedo vd disks` |
| `vd image` | Exporte une image brute d'un disque virtuel sur partition. | Disque virtuel (.fdd) |  | Réversible | `filedo vd image` |
| `vd adopt` | Ajoute une partition GPT FileDO existante au registre. | Partition GPT | `as` | Réversible, Droits administrateur requis | `filedo vd adopt` |
| `vd guard` | Active, désactive ou inspecte la garde de sauvegarde à l'arrêt. | Aucune cible | `action` (`on`, `off`, `run`, `status`) | Réversible, Droits administrateur requis | `filedo vd guard` |
| `vd register` | Enregistre l'association .fdd et les menus de l'Explorateur. | Aucune cible | `-all-users` | Réversible | `filedo vd register` |
| `vd unregister` | Supprime l'association .fdd et les menus de l'Explorateur. | Aucune cible | `-all-users` | Réversible | `filedo vd unregister` |

**Outils et automatisation**

| Commande | Ce qu'elle fait | S'applique à | Paramètres | Sécurité | Exemple |
|---|---|---|---|---|---|
| `assistant` | Ouvre un dossier existant dans un assistant IA installé ; avec --list, affiche les assistants installés au lieu de l'ouvrir. | Dossier | `--use`; `--list` | Réversible | `filedo assistant C:\Work\site --use claude` |
| `lock acquire` | Prendre un verrou de coordination. | Fichier | `--reason`; `--wait`; `--owner-pid` | Réversible | `filedo lock acquire D:\Work\build.lock --reason "nightly build" --wait 5m --json` |
| `lock status` | Afficher l'état et le détenteur d'un fichier de verrou. | Fichier |  | Lecture seule | `filedo lock status D:\Work\build.lock --json` |
| `lock release` | Libérer un verrou de coordination. | Fichier | `--token` | Réversible | `filedo lock release D:\Work\build.lock --token 0123456789abcdef0123456789abcdef` |
| `watch` | Surveiller les changements d’un dossier. | Dossier | `--recursive`; `--include`; `--exclude`; `--debounce` - par défaut 200ms; `--duration`; `--jsonl` | Lecture seule | `filedo watch D:\Work\out --recursive --duration 10m --jsonl` |
| `tail` | Suivre un fichier journal qui grandit. | Fichier | `--contains`; `--pattern`; `--from-start`; `--duration`; `--jsonl` | Lecture seule | `filedo tail D:\Work\build.log --contains ERROR --duration 5m` |
| `tempdir` | Indiquer où se trouve le dossier TEMP. | Aucune cible |  | Lecture seule | `filedo tempdir --json` |
| `tempdir set` | Déplacer le dossier TEMP. | Dossier |  | Réversible | `filedo tempdir set D:\Temp --dry-run` |
| `tempdir restore` | Rétablir le dossier TEMP. | Aucune cible |  | Réversible | `filedo tempdir restore --dry-run` |
| `process stop` | Arrêter un ou plusieurs processus locaux vérifiés (ou leurs arbres de descendants avec --tree) après verrouillage du handle et contrôles d'identité et de sécurité. | Aucune cible | `--pid` (>= 1 pid); `--name`; `--started`; `--path-under`; `--cmdline-contains`; `--tree`; `--force`; `--wait` - par défaut 3s; `--settle`; `--allow-missing` | Définitif, Confirmation requise | `filedo process stop --pid 1234 --name worker.exe --dry-run --json` |
| `process watch` | Mesurer pendant un temps un processus local ou son arbre et rendre un verdict selon des budgets facultatifs. | Aucune cible | `--pid` (>= 1 pid); `--name`; `--tree`; `--interval` - par défaut 1s; `--duration`; `--max-working-set`; `--max-private`; `--max-handles` (>= 1); `--max-growth`; `--samples` | Lecture seule | `filedo process watch --pid 1234 --duration 30s --max-private 500MB --json` |
| `replace-text` (aussi `text-replace`, `treplace`) | Remplace du texte brut ou des motifs regex .NET (--regex) et insère, ajoute ou supprime des lignes, de façon atomique en gardant encodage et fins de ligne. | Fichier, Dossier | `--summary`; `--old-file`; `--new-file`; `--pairs`; `--plan`; `--regex`; `--insert-after`; `--insert-before`; `--append`; `--delete-lines`; `--expect`; `--allow-shrink`; `--max-shrink` (1..99 percent); `--allow-empty`; `--encoding`; `--literal-newlines`; `--line-endings` (`auto`, `crlf`, `lf`) | Réversible | `filedo replace-text D:\Work\cfg.ini --old-file old.txt --new-file new.txt --dry-run` |
| `write-text` (aussi `writetext`, `wtext`) | Écrit du texte exact de façon atomique dans un seul fichier depuis --text ou --stdin, ou l'ajoute à la fin avec --append ; un fichier existant n'est pas modifié sans --replace. | Fichier | `--text`; `--stdin`; `--replace`; `--append`; `--at`; `--truncate`; `--encoding`; `--bom`; `--base64`; `--create-parents`; `--if-changed`; `--line-endings` (`auto`, `crlf`, `lf`); `--expect-version`; `--no-flush`; `--fill`; `--set-length`; `--writes-from` | Définitif | `filedo write-text notes.txt --text "Hello UTF-8" --json` |
| `wait` (aussi `wait-for`, `waitfor`) | Attend qu'un fichier, dossier, journal, processus ou périphérique remplisse une condition dans un délai donné. | Fichier, Dossier, Aucune cible | `--exists`; `--absent`; `--stable` (>= 1ms duration) - par défaut 2s; `--unlocked`; `--contains`; `--from-start`; `--pid` (>= 1 pid); `--any`; `--all`; `--allow-missing`; `--device`; `--timeout` (>= 1ms duration); `--for` (>= 0ms duration); `--poll` (>= 10ms duration) - par défaut 200ms; `--name`; `--port`; `--closed`; `--probe-timeout` (>= 1ms duration) - par défaut 1s; `--while-pid` (>= 1 pid); `--listen-pid` (>= 1 pid); `--url`; `--status`; `--method` (`HEAD`, `GET`) - par défaut HEAD; `--no-follow`; `--request-timeout` (>= 1ms duration) - par défaut 5s; `--message`; `--kind` (`stop`, `pause`, `attention`, `info`); `--agent-id`; `--project`; `--ticket` | Lecture seule | `filedo wait D:\Build\out.zip --stable 2s --timeout 60s` |
| `run` | Lancer un programme avec sa sortie enregistrée dans un journal, l’arrêter sur une limite de temps ou de silence, ou le laisser en arrière-plan et le piloter par son numéro. | Aucune cible | `--timeout` (>= 1ms duration); `--silence-timeout` (>= 1ms duration); `--log`; `--err-log`; `--max-log-bytes` (>= 1 bytes) - par défaut 50MB; `--tail` (>= 1) - par défaut 20; `--max-errors` (>= 1) - par défaut 20; `--error-pattern`; `--cwd`; `--keep-descendants`; `--echo`; `--detach`; `--lock`; `--lock-wait` (>= 1ms duration); `--lock-reason`; `--sandbox` (`none`, `light`, `strict`, `vm`) - par défaut none; `--sandbox-ro`; `--sandbox-rw`; `--sandbox-net`; `--sandbox-max-memory` (>= 1 bytes); `--sandbox-max-processes` (>= 1); `--sandbox-cpu` (1..100); `--running`; `--limit` (>= 1) | Partiellement réversible | `filedo run --timeout 10m --silence-timeout 2m -- go test ./...` |
| `probe-port` | Tester jusqu'à 64 cibles TCP host:port en parallèle et indiquer open, refused, timeout ou dns-error avec le délai (lecture seule). | Aucune cible | `--timeout` (>= 1ms duration) - par défaut 3s; `--concurrency` (1..32) - par défaut 16 | Lecture seule | `filedo probe 127.0.0.1:8080 127.0.0.1:9222 --timeout 2s --json` |
| `ping` | Envoyer des requêtes écho ICMPv4 ou ICMPv6 à un hôte sans élévation et indiquer la joignabilité avec le temps de réponse (lecture seule). | Aucune cible | `--count` (1..100) - par défaut 1; `--timeout` (1ms..60s duration) - par défaut 3s | Lecture seule | `filedo ping 127.0.0.1 --count 2 --timeout 2s --json` |
| `fetch check` | Vérifier une adresse web : statut, adresse finale, redirections, type et taille du contenu, temps de réponse et expiration du certificat TLS (lecture seule). | Aucune cible | `<url>`; `--method` (`HEAD`, `GET`) - par défaut HEAD; `--fingerprint`; `--timeout` - par défaut 15s; `--max-redirects` - par défaut 10; `--no-follow` | Lecture seule | `filedo fetch check https://example.com --json` |
| `fetch get` | Télécharger un fichier en HTTP ou HTTPS, de façon atomique, avec vérification de somme de contrôle et reprise. | Aucune cible | `<url>`; `<dst>`; `--expect`; `--sha256`; `--sha384`; `--sha512`; `--sha1`; `--md5`; `--crc32`; `--algo` (`sha256`, `sha384`, `sha512`, `sha1`, `md5`, `crc32`) - par défaut sha256; `--header`; `--replace`; `--timeout`; `--max-redirects` - par défaut 10 | Définitif | `filedo fetch get https://example.com/file.zip file.zip --sha256 <hex> --json` |
| `from` (aussi `batch`, `script`) | Exécute une liste de commandes FileDO tirée d'un fichier texte, une par ligne. | Fichier de liste ou de plan | `--reset`; `--stop-on-error` | Partiellement réversible, Confirmation requise | `filedo from commands.lst` |
| `chain` | Exécute des étapes FileDO en ligne, stdin ou fichier avec pré-contrôles et portes. | Fichier de liste ou de plan, Aucune cible | `--step`; `--as`; `--require`; `--stdin`; `--file`; `--detail-file`; `--overwrite`; `--with-data`; `--continue-on-error`; `--stop-on-error`; `--items-from`; `--jsonl`; `--max-step-data` (1B..64MB bytes) | Partiellement réversible, Confirmation requise | `filedo chain --step "D:\Src info" --as info` |
| `apply` (aussi `apply-plan`) | Applique un plan --plan-out après avoir vérifié que les fichiers sur disque n'ont pas changé ; chaque élément en conflit suit son propre champ decision (keep, skip, replace vers la Corbeille, newer, rename). | Fichier de liste ou de plan | `del` (`del`, `move`); `move-dir` | Réversible, Confirmation requise | `filedo apply temp\plan.json --dry-run` |
| `receipt verify` | Valide le sceau SHA-256 d'un reçu et vérifie optionnellement les fichiers sur disque (--check-files). | Fichier de liste ou de plan | `--check-files` | Lecture seule | `filedo receipt verify proof.json --check-files` |
| `hist` (aussi `history`) | Montre ce que FileDO a fait récemment. | Aucune cible | `count` (>= 1 entries) - par défaut 10 | Lecture seule | `filedo hist 10` |
| `fdsec register` (aussi `fds register`) | Ajoute à l'Explorateur le menu File DO.. et le type de fichier .fd-sec. | Aucune cible | `-all-users` | Réversible | `filedo fdsec register` |
| `fdsec unregister` (aussi `fds unregister`) | Retire de l'Explorateur exactement ce que Register a ajouté. | Aucune cible | `-all-users` | Réversible | `filedo fdsec unregister` |
| `query system` | Affiche la version de Windows, l'architecture, le temps actif, les cœurs et la RAM. | Aucune cible |  | Lecture seule | `filedo query system --json` |
| `query cpu` | Mesure l'utilisation globale du processeur Windows sur un court intervalle. | Aucune cible |  | Lecture seule | `filedo query cpu --json` |
| `query firmware` | Affiche le fabricant et le modèle de la carte mère, la version et la date du BIOS et la révision du microcode du processeur. | Aucune cible |  | Lecture seule | `filedo query firmware --json` |
| `query memory` | Afficher la mémoire physique et validée, les fichiers d'échange, les réserves du noyau et les programmes les plus lourds. | Aucune cible | `--limit` (1..500) - par défaut 10; `--group` (`name`, `tree`, `none`) - par défaut name | Lecture seule | `filedo query memory --group tree --limit 5 --json` |
| `query processes` | Lister les processus actifs avec PID, parent, chemin, mémoire et démarrage, chercher dans les lignes de commande, afficher les arbres ou classer les plus gros consommateurs mémoire/CPU. | Aucune cible | `--name`; `--pid` (>= 1 pid); `--details`; `--modules`; `--threads`; `--cmdline`; `--tree`; `--top` (`memory`, `cpu`); `--limit` (1..500); `--sample` - par défaut 1s; `--no-group` | Lecture seule | `filedo query processes --json` |
| `query ports` | Lister les ports TCP et UDP avec adresses, état, PID, nom du programme, chemin et ligne de commande, ou renvoyer un port local libre. | Aucune cible | `--listen`; `--protocol` (`tcp`, `udp`, `all`); `--port` (1..65535); `--pid` (>= 1); `--name`; `--address`; `--free`; `--range`; `--host` - par défaut 127.0.0.1 | Lecture seule | `filedo query ports --listen --json` |
| `query adapters` | Lister les cartes réseau avec état, type, MAC, MTU, adresses IPv4 et IPv6, passerelles et serveurs DNS. | Aucune cible | `--all`; `--match` | Lecture seule | `filedo query adapters --json` |
| `query neighbors` | Lister la table des voisins IPv4 et IPv6 (ARP/ND) du système : adresse, MAC, état et interface, éventuellement filtrée par adresse IP. | Aucune cible | `<ip>` | Lecture seule | `filedo query neighbors --json` |
| `query dns` | Résoudre les enregistrements A, AAAA, CNAME, MX, NS, TXT et PTR avec la durée de la requête. | Aucune cible | `<host>`; `--type` (`a`, `aaaa`, `cname`, `mx`, `ns`, `txt`, `ptr`, `all`) - par défaut all; `--timeout` - par défaut 5s | Lecture seule | `filedo query dns localhost --type a --json` |
| `query drives` | Liste les lecteurs locaux avec nom, système de fichiers et espace libre. | Aucune cible |  | Lecture seule | `filedo query drives --json` |
| `query devices` | Lister les périphériques Windows présents avec identifiants et état, ou filtrer par classe ou par texte. | Aucune cible | `--class`; `--match` | Lecture seule | `filedo query devices --json` |
| `query git` | Lit la racine du dépôt, la branche, l'état et les commits Git d'un fichier. | Fichier | `--limit` (>= 1 commits) | Lecture seule | `filedo query git --limit 5 -- README.md` |
| `query vm` | Liste les invités Hyper-V de cet ordinateur avec état, durée de fonctionnement, mémoire, processeurs, adresses réseau et fichiers de disque, ou un invité par son nom exact. | Aucune cible | `--name` | Lecture seule | `filedo query vm --json` |
| `query past` | Interroge les processus, la charge ou les modifications de dossiers enregistrés par le service FileDO ; affiche les lacunes en premier. | Aucune cible | `<topic>` (`processes`, `load`, `folders`); `--last` - par défaut 1h; `--from`; `--to`; `--name`; `--text`; `--path`; `--limit` (1..1000) - par défaut 100 | Lecture seule | `filedo query past processes --last 2h --json` |
| `query path` | Résoudre un nom de programme dans le chemin de recherche : toutes les correspondances dans l'ordre, celle qui s'exécute, les copies cachées et les dossiers défectueux. | Aucune cible | `<program>` | Lecture seule | `filedo query path git --json` |
| `query certificates` | Lister un magasin de certificats de l'utilisateur ou de l'ordinateur : objet, émetteur, empreinte et validité ; jamais de clé privée. | Aucune cible | `--store` - par défaut My; `--subject`; `--scope` (`user`, `machine`) - par défaut user | Lecture seule | `filedo query certificates --store My --subject "CN=" --json` |
| `query env` | Lister les variables d'environnement du processus, de l'utilisateur ou de l'ordinateur ; ce qui ressemble à un secret est masqué. | Aucune cible | `<name>`; `--match`; `--scope` (`process`, `user`, `machine`) - par défaut process; `--reveal` | Lecture seule | `filedo query env --match java --json` |
| `query apps` | Lister les programmes installés, les paquets Store et les entrées winget, Scoop et Chocolatey avec version, éditeur et portée. | Aucune cible | `--match`; `--source` (`desktop`, `store`, `winget`, `scoop`, `chocolatey`); `--all-entries` | Lecture seule | `filedo query apps --match python --json` |
| `query registry` | Lire une clé du Registre : ses sous-clés et ses valeurs avec leur type, ou une seule valeur ; absente et accès refusé sont distingués. | Aucune cible | `<key>`; `--value`; `--limit` (1..5000) - par défaut 200; `--reveal`; `--recurse` | Lecture seule | `filedo query registry HKCU\Environment --json` |
| `query services` | Lister les services Windows avec état, mode de démarrage, numéro de processus, compte et programme, ou les filtrer. | Aucune cible | `--match`; `--state` (`running`, `stopped`, `paused`, `starting`, `stopping`, `resuming`, `pausing`) | Lecture seule | `filedo query services --state running --json` |
| `query tasks` | Lister les tâches planifiées de tous les dossiers avec état, dernière exécution et résultat, prochaine exécution et exécutions manquées, ou les filtrer. | Aucune cible | `--match`; `--state` (`ready`, `running`, `queued`, `disabled`, `unknown`) | Lecture seule | `filedo query tasks --match backup --json` |
| `query events` | Lire les entrées récentes des journaux d'événements par journal, source, niveau, numéro et heure, les plus récentes d'abord et jamais plus que la limite. | Aucune cible | `--log`; `--source`; `--level`; `--id`; `--last` - par défaut 24h; `--from`; `--to`; `--limit` (1..1000) - par défaut 50 | Lecture seule | `filedo query events --level error,critical --last 2h --json` |
| `task register` | Enregistrer une tâche planifiée qui lance un programme chaque jour ou à l’ouverture de session, avec un aperçu. | Aucune cible | `name`; `--daily`; `--days`; `--logon`; `--start-in`; `--start-when-available`; `--time-limit` (>= 0s duration); `--priority` (0..10) - par défaut 7; `--description`; `--run-level` (`limited`, `highest`) - par défaut limited; `--run-only-if-idle`; `--idle-duration` (>= 1s duration); `--idle-wait` (>= 0s duration); `--stop-on-idle-end`; `--no-stop-on-idle-end`; `--restart-on-idle`; `--no-restart-on-idle`; `--replace`; `program`; `args` | Réversible | `filedo task register NightlyCheck --daily 03:30 --dry-run -- cmd.exe /c exit 0` |
| `task remove` | Supprimer une tâche planifiée, avec un aperçu et une annulation. | Aucune cible | `name` | Réversible | `filedo task remove NightlyCheck --dry-run` |
| `task show` | Afficher une tâche planifiée : état, dernière et prochaine exécution, XML d'inscription, actions et déclencheurs. | Aucune cible | `name` | Lecture seule | `filedo task show \Microsoft\Windows\Defrag\ScheduledDefrag --json` |
| `power` | Arrêter, redémarrer, mettre en veille ou en veille prolongée, réveiller un ordinateur, ou éteindre son écran. | Aucune cible | `action` (`status`, `shutdown`, `restart`, `sleep`, `hibernate`, `screen-off`, `screen-on`, `wake`, `cancel`); `--delay` (0s..30d duration); `--wake-after` (30s..30d duration); `--mac`; `--reopen-apps`; `--force`; `--no-wait` | Partiellement réversible | `filedo power status --json` |
| `vm start` | Démarre un invité Hyper-V par son nom et attend qu'il fonctionne. | Aucune cible | `guest`; `--wait` (>= 1ms duration) - par défaut 120s | Réversible | `filedo vm start STAGING` |
| `vm stop` | Arrête un invité Hyper-V par son propre arrêt et attend qu'il soit éteint. | Aucune cible | `guest`; `--wait` (>= 1ms duration) - par défaut 120s | Réversible | `filedo vm stop STAGING` |
| `vm save` | Mettre en veille un invité Hyper-V en enregistrant son état. | Aucune cible | `guest`; `--wait` (>= 1ms duration) - par défaut 120s | Réversible | `filedo vm save STAGING` |
| `vm restart` | Redémarrer un invité Hyper-V. | Aucune cible | `guest`; `--force`; `--wait` (>= 1ms duration) - par défaut 120s | Réversible | `filedo vm restart STAGING` |
| `vm resume` | Réveiller un invité Hyper-V suspendu ou enregistré. | Aucune cible | `guest`; `--wait` (>= 1ms duration) - par défaut 120s | Réversible | `filedo vm resume STAGING` |
| `can` | Répondre si cette copie de FileDO prend en charge une commande et ses options. | Aucune cible |  | Lecture seule | `filedo can copy --keep-tree` |
| `copies` | Lister les copies de FileDO, leurs versions et celle lancée par défaut. | Aucune cible |  | Lecture seule | `filedo copies` |
| `mcp` | Démarre le serveur Model Context Protocol qui permet aux programmes agents d'appeler les commandes FileDO. | Aucune cible |  | Partiellement réversible | `filedo mcp` |
| `engine serve` | Démarre une session moteur NDJSON persistante via des tubes privés stdin et stdout. | Aucune cible | `--idle-timeout` (>= 1ms duration) - par défaut 60s | Partiellement réversible | `filedo engine serve --idle-timeout 60s` |
| `commands` | Affiche la liste des commandes acceptées par le programme. | Aucune cible | `--developer`; `--compact` | Lecture seule | `filedo commands` |
| `version` (aussi `--version`) | Affiche le nom du produit, sa version et la version du jeu de commandes. | Aucune cible |  | Lecture seule | `filedo version` |
| `status` | Indique si l'application fenêtrée FileDO est active et prête. | Aucune cible |  | Lecture seule | `filedo status` |
| `show` (aussi `ui`, `gui`, `-ui`, ``, ``, `--startup`, `--legacy-builder`) | Met la fenêtre principale au premier plan ou l'ouvre. | Aucune cible |  | Lecture seule | `filedo show` |
| `quit` | Ferme proprement l'application fenêtrée FileDO en cours. | Aucune cible | `--stop-jobs` | Lecture seule | `filedo quit` |
| `disk-manager show` (aussi `dm`, `-dm`, `--disks`, `--startup --disks`) | Ouvre ou met au premier plan la fenêtre Gestionnaire de disques. | Aucune cible |  | Lecture seule | `filedo disk-manager show` |
| `settings show` | Ouvre la page Paramètres de la fenêtre principale. | Aucune cible |  | Lecture seule | `filedo settings show` |
| `tray start` (aussi `--startup --tray`) | Démarre l'application masquée dans la zone de notification. | Aucune cible |  | Lecture seule | `filedo tray start` |
| `job list` | Liste les tâches en cours dans la fenêtre principale et le Gestionnaire. | Aucune cible | `--state` (`running`, `queued`, `done`, `all`) - par défaut all | Lecture seule | `filedo job list` |
| `job stop` | Demande l'arrêt propre des tâches en cours et attend leur fin. | Aucune cible | `--id`; `--where` (`all`, `shell`, `manager`) - par défaut all | Lecture seule | `filedo job stop` |
| `job run` | Confie une commande FileDO à l'hôte des tâches de la zone de notification et répond aussitôt avec son identifiant. | Aucune cible | `--place` (`now`, `line`, `queue`) - par défaut now; `--queue`; `--origin` (`owner`, `schedule`, `agent`, `script`) - par défaut script | Réversible | `filedo job run --place line -- copy C:\Photos E:\Backup\Photos` |
| `job start` | Démarrer maintenant une tâche en attente du gestionnaire de tâches, sans attendre sa ligne ou sa file. | Aucune cible | `--id` | Réversible | `(filedo job start --id j20261217120000-1a2b3c4d --json \| ConvertFrom-Json).data.outcome` |
| `job continue` | Relancer une tâche arrêtée comme une nouvelle exécution, en reprenant là où la commande le permet. | Aucune cible | `--id` | Réversible | `(filedo job continue --id j20261217120000-1a2b3c4d --json \| ConvertFrom-Json).data.runId` |
| `job move` | Déplacer une tâche en attente dans une file nommée. | Aucune cible | `--id`; `--queue` | Réversible | `filedo job move --id j20261217120000-1a2b3c4d --queue NAS` |
| `job hold` | Suspendre une file nommée pour qu’elle ne démarre aucune tâche, ou la libérer avec --off. | Aucune cible | `--queue`; `--off` | Réversible | `filedo job hold --queue NAS` |
| `exchange status` | Indiquer hors ligne l'état du compte d'échange, le serveur et les fonctions actives de FileDO Commander. | Aucune cible | `--result` | Lecture seule | `filedo exchange status` |
| `exchange sign-in` | Connecter FileDO Commander à un compte d'échange ou en créer un sans ouvrir de fenêtre. | Aucune cible | `--server`; `--connection-file`; `--login`; `--secret-file`; `--code`; `--invitation-word-file`; `--fingerprint`; `--device-name`; `--replace`; `--result` | Réversible | `filedo exchange sign-in --server exchange.example.org:443 --login anna --secret-file C:\temp\pass.txt` |
| `exchange sign-out` | Retirer les dossiers publiés, effacer les autorisations et déconnecter FileDO Commander. | Aucune cible | `--yes`; `--result` | Réversible | `filedo exchange sign-out --yes` |
| `exchange link` | Associer cet ordinateur et un autre appareil au moyen d'un fichier de lien à usage unique. | Aucune cible | `--out`; `--overwrite`; `--from`; `--device-name`; `--result` | Réversible | `filedo exchange link --out device-link.fmslink` |
| `exchange devices` | Lister les appareils du compte d'échange et ceux qui sont associés à cet ordinateur. | Aucune cible | `--result` | Lecture seule | `filedo exchange devices` |
| `exchange device-remove` | Retirer un appareil des appareils associés de votre compte. | Aucune cible | `--device`; `--yes`; `--result` | Réversible | `filedo exchange device-remove --device <id> --yes` |
| `exchange mode` | Basculer le mode d'accès cible local de ce PC entre personal et strict. | Aucune cible | `personal\|strict` (`personal`, `strict`); `--yes`; `--result` | Réversible | `filedo exchange mode strict --yes` |
| `antivirus status` | Indiquer si les fichiers propres à FileDO figurent dans les exclusions de Microsoft Defender. | Aucune cible |  | Lecture seule | `filedo antivirus status` |
| `antivirus add` | Ajouter les fichiers et processus propres à FileDO aux exclusions de Microsoft Defender. | Aucune cible | `--yes` | Réversible, Droits administrateur requis | `filedo antivirus add --yes` |
| `antivirus remove` | Retirer les fichiers et processus propres à FileDO des exclusions de Microsoft Defender. | Aucune cible |  | Réversible, Droits administrateur requis | `filedo antivirus remove` |
| `open` (aussi `{path}`, `--mount {path}`, `--mount-ro {path}`, `--unmount {path}`, `--info {path}`, `--verify {path}`, `--compact {path}`, `--password {path}`, `--seal {path}`, `--export {path}`) | Ouvre un conteneur .fdd ou .fd-sec dans sa propre fenêtre. | Disque virtuel (.fdd), Conteneur sécurisé (.fd-sec), Fichier | `--path`; `--mode` (`mount`, `mount-ro`, `unmount`, `info`, `verify`, `compact`, `password`, `seal`, `export`) - par défaut mount | Lecture seule | `filedo_win.exe open --path C:\a\secret.fd-sec` |
| `data append` | Valider et ajouter des lignes JSON compactes à un journal JSONL sous verrou exclusif Windows en préservant encodage et fins de ligne. | Fichier | `--record`; `--stdin`; `--record-file`; `--lines`; `--format` (`jsonl`); `--encoding` | Définitif | `filedo data append D:\Logs\events.jsonl --record "{\"event\":\"ok\"}" --json` |
| `data patch` | Appliquer de façon atomique des mises à jour ou suppressions ciblées dans un fichier JSON, XML, INI ou CSV, avec aperçu --dry-run et annulation. | Fichier | `--set`; `--delete`; `--ops`; `--string`; `--create`; `--no-undo`; `--format` (`json`, `xml`, `ini`, `csv`); `--encoding`; `--delimiter`; `--no-header` | Réversible | `filedo data patch D:\Config\app.json --set server.port=8443 --dry-run --json` |
| `android log` | Lit le logcat Android via adb avec délai maximal, filtres par application, balise et niveau et limite de lignes, ou attend l'apparition d'un texte. Ne vide jamais logcat sans --clear. | Aucune cible | `--app`; `--tag`; `--level` (`V`, `D`, `I`, `W`, `E`, `F`, `verbose`, `debug`, `info`, `warn`, `error`, `fatal`); `--limit` (1..5000); `--timeout` - par défaut 5s; `--contains`; `--from-start`; `--all`; `--clear` | Partiellement réversible | `filedo android log --host adb --app com.example.app --level W --limit 100 --json` |
| `android packages` | Liste les paquets Android installés avec versionName et versionCode via adb, ou installe un .apk local en mise à jour conservant les données. Ne désinstalle jamais et n'efface jamais les données. | Aucune cible | `--name`; `--third-party`; `--system`; `--limit` (>= 1); `--install` | Partiellement réversible | `filedo android packages --host adb --third-party --json` |
| `agents list` | Lister les agents de tous les projets configurés. | Aucune cible | `--project`; `--state` (`alive`, `silent`) | Lecture seule | `filedo agents list --json` |
| `agents send` | Envoyer un message ciblé à un agent. | Aucune cible | `--kind` (`stop`, `pause`, `attention`, `info`); `--to-agent`; `--to-project`; `--to-ticket`; `--text`; `--ticket`; `--path`; `--ttl-minutes` (>= 1); `--expires-at`; `--msg-id`; `--agent-id`; `--agent-name`; `--program`; `--project`; `--sender-ticket` | Réversible | `filedo agents send --kind attention --to-agent agent-2 --text "Check shared config" --json` |
| `agents read` | Lire les messages ciblés de l'agent. | Aucune cible | `--agent-id`; `--agent-name`; `--program`; `--project`; `--ticket`; `--kind`; `--target-type` (`agent`, `project`, `ticket`); `--target-value`; `--include-confirmed`; `--include-others`; `--include-expired`; `--sent-by-me`; `--no-delivery-ack` | Réversible | `filedo agents read --agent-id agent-2 --project app --json` |
| `agents confirm` | Confirmer un message d'agent. | Aucune cible | `--msg-id`; `--note`; `--agent-id`; `--agent-name`; `--program`; `--project`; `--ticket` | Réversible | `filedo agents confirm msg-20261229-070000-abcdef123456 --agent-id agent-2 --json` |
| `agents ask` | Poser une question dans un échange Q&R borné entre agents. | Aucune cible | `--to-agent`; `--exchange`; `--ticket`; `--text`; `--max-rounds` (>= 1); `--agent-id`; `--agent-name`; `--program`; `--project`; `--sender-ticket` | Réversible | `filedo agents ask --to-agent agent-2 --ticket T-42 --text "Which edge case applies?" --json` |
| `agents answer` | Répondre à une question dans un échange Q&R ouvert entre agents. | Aucune cible | `--exchange`; `--text`; `--agent-id`; `--agent-name`; `--program`; `--project`; `--ticket` | Réversible | `filedo agents answer --exchange qa-20261229-070000-abcdef123456 --text "Handle empty input first." --agent-id agent-2 --json` |
| `agents exchanges` | Lister les échanges Q&R entre agents. | Aucune cible | `--id`; `--ticket`; `--status` (`open`, `closed`); `--project` | Lecture seule | `filedo agents exchanges --ticket T-42 --status open --json` |
| `session start` | Démarrer une session gérée à partir d'un profil. | Aucune cible | `--profile`; `--cwd`; `--prompt`; `--title`; `--model`; `--env`; `--slot`; `--wait` (>= 0); `--sender`; `--agent-id`; `--project`; `--ticket` | Réversible | `filedo session start --profile worker --cwd C:\work --prompt "Run checks" --json` |
| `session list` | Lister les sessions gérées. | Aucune cible | `--all` | Lecture seule | `filedo session list --json` |
| `session status` | Consulter le statut d'une session gérée. | Aucune cible | `<id>` | Lecture seule | `filedo session status sess-0123456789abcdef --json` |
| `session output` | Lire la sortie d'une session depuis un décalage. | Aucune cible | `<id>`; `--offset` (>= 0 bytes) - par défaut 0; `--max-bytes` (>= 1 bytes); `--follow` (>= 0) | Lecture seule | `filedo session output sess-0123456789abcdef --offset 0 --max-bytes 65536 --json` |
| `session message` | Envoyer un message à une session active. | Aucune cible | `<id>`; `--text`; `--sender` | Partiellement réversible | `filedo session message sess-0123456789abcdef --text "Status update?" --json` |
| `session interrupt` | Interrompre le tour d'une session. | Aucune cible | `<id>` | Réversible | `filedo session interrupt sess-0123456789abcdef --json` |
| `session stop` | Arrêter une session gérée. | Aucune cible | `<id>`; `--grace` (>= 0) | Partiellement réversible | `filedo session stop sess-0123456789abcdef --grace 2s --json` |
| `session resources` | Afficher les ressources hôte, les emplacements de session et les appareils. | Aucune cible |  | Lecture seule | `filedo session resources --json` |
| `gateway status` | Afficher l'état du moteur MCP partagé. | Aucune cible |  | Lecture seule | `filedo gateway status --json` |
| `gateway stop` | Arrêter le moteur MCP partagé. | Aucune cible | `--force` | Partiellement réversible | `filedo gateway stop --json` |
| `gateway enable` | Activer la passerelle MCP partagée. | Aucune cible |  | Réversible | `filedo gateway enable --json` |
| `gateway disable` | Désactiver la passerelle MCP partagée. | Aucune cible |  | Réversible | `filedo gateway disable --json` |
| `devices` (aussi `devices list`) | Afficher les ordinateurs configurés, les appareils Android, la connectivité actuelle et le détenteur du bail. | Aucune cible | `--fresh`; `--kind` (`windows`, `android`); `--name`; `--timeout` (1ms..60s duration) | Lecture seule | `filedo devices --json` |
| `devices claim` | Réserver exclusivement un ou plusieurs baux pour cette session et ce détenteur. | Aucune cible | `<target>`; `--any`; `--reason`; `--holder`; `--session`; `--project`; `--owner-pid` (>= -1) - par défaut 0; `--transcript` | Réversible | `filedo devices claim node:box-a --reason "smoke test" --json` |
| `devices release` | Libérer un ou plusieurs baux après vérification de propriété. | Aucune cible | `<target>`; `--all`; `--holder`; `--session`; `--owner-session` | Réversible | `filedo devices release node:box-a --json` |
| `devices renew` | Renouveler l'horodatage d'activité sur un ou plusieurs baux détenus. | Aucune cible | `<target>`; `--all`; `--holder`; `--session` | Réversible | `filedo devices renew node:box-a --json` |
| `devices sweep` | Supprimer les fichiers de bail orphelins ou expirés du stockage configuré. | Aucune cible |  | Réversible | `filedo devices sweep --json` |
| `priv status` | Afficher les commutateurs d'opérations privilégiées actifs. | Aucune cible |  | Lecture seule | `filedo priv status --json` |
| `priv service` | Exécuter une action typée et auditée sur un service Windows. | Aucune cible |  | Partiellement réversible | `filedo priv service restart MyTestSvc --json` |
| `priv env` | Gérer les variables d'environnement machine de façon réversible. | Aucune cible | `--expand` | Réversible | `filedo priv env set APP_MODE staging --json` |
| `priv firewall` | Gérer les règles de pare-feu Windows marquées FileDO via le service. | Aucune cible | `--direction` (`in`, `out`) - par défaut in; `--action` (`allow`, `block`) - par défaut allow; `--protocol` (`tcp`, `udp`, `any`) - par défaut tcp; `--local-ports`; `--remote-ports`; `--program`; `--profile` (`domain`, `private`, `public`, `any`) - par défaut any | Réversible | `filedo priv firewall list --json` |
| `priv hosts` | Modifier un bloc réversible et géré dans le fichier hosts. | Aucune cible | `--entry` | Réversible | `filedo priv hosts set dev-local --entry 127.0.0.1=app.local --json` |
| `priv installer` | Lancer silencieusement un installateur local après vérification SHA-256 obligatoire. | Aucune cible | `--sha256`; `--timeout`; `--arg` | Partiellement réversible | `filedo priv installer run C:\Temp\setup.msi --sha256 <64-hex> --json` |
| `priv run` | Lancer un exécutable approuvé sous le commutateur séparé elevated-run. | Aucune cible | `--cwd`; `--sha256`; `--timeout`; `--arg` | Partiellement réversible | `filedo priv run C:\Tools\approved.exe --json -- --version` |
| `priv rollback` | Lister ou restaurer les instantanés des opérations privilégiées. | Aucune cible |  | Réversible | `filedo priv rollback list --json` |
| `shell open` | Ouvrir un fichier, un dossier ou une URL via ShellExecuteExW sans bloquer. | Aucune cible | `target`; `--verb`; `--params`; `--working-dir`; `--show` (`normal`, `minimized`, `maximized`, `hidden`) - par défaut normal | Partiellement réversible | `filedo shell open https://example.com --dry-run --json` |
| `shell reveal` | Révéler un élément dans FileDO Commander (par défaut si installé) ou l'Explorateur Windows. | Aucune cible | `path`; `--app` (`auto`, `commander`, `explorer`) - par défaut auto | Lecture seule | `filedo shell reveal C:\work\note.txt --app explorer --dry-run --json` |
| `shell shortcut read` | Lire cible, arguments, dossier de travail, description, icône et style de fenêtre d'un fichier .lnk. | Aucune cible | `path` | Lecture seule | `filedo shell shortcut read C:\work\app.lnk --json` |
| `shell shortcut create` | Créer un fichier .lnk avec cible, arguments, dossier de travail, icône et style de fenêtre. | Aucune cible | `path`; `--target`; `--args`; `--working-dir`; `--description`; `--icon`; `--icon-index` (>= 0) - par défaut 0; `--window-style` (`normal`, `minimized`, `maximized`, `hidden`) - par défaut normal; `--overwrite` | Réversible | `filedo shell shortcut create C:\work\app.lnk --target C:\Windows\notepad.exe --dry-run --json` |
| `shell shortcut update` | Modifier partiellement cible, arguments, dossier, description, icône ou style de fenêtre. | Aucune cible | `path`; `--target`; `--args`; `--working-dir`; `--description`; `--icon`; `--icon-index` (>= 0); `--window-style` (`normal`, `minimized`, `maximized`, `hidden`) | Réversible | `filedo shell shortcut update C:\work\app.lnk --description Notes --dry-run --json` |
| `shell recycle list` | Lister les éléments avec chemin d'origine, taille, date de suppression et ID. | Aucune cible | `--drive`; `--match`; `--limit` (>= 0) - par défaut 0 | Lecture seule | `filedo shell recycle list --limit 10 --json` |
| `shell recycle restore` | Restaurer un élément par ID ou chemin d'origine. | Aucune cible | `--id`; `--original-path`; `--target-dir`; `--drive` | Réversible | `filedo shell recycle restore --id C:ABC123 --dry-run --json` |
| `shell recycle empty` | Vider définitivement la Corbeille; exige --confirm EMPTY. | Aucune cible | `--drive`; `--confirm`; `--force`; `--yes` | Définitif, Confirmation requise | `filedo shell recycle empty --dry-run --json` |
| `shell handler` | Lecture seule de l'association Windows pour une extension, un fichier ou une URI. | Aucune cible | `target`; `--verb` - par défaut open | Lecture seule | `filedo shell handler .txt --json` |
| `shell drive list` | Afficher les mappages réseau Windows actuels et enregistrés. | Aucune cible |  | Lecture seule | `filedo shell drive list --json` |
| `shell drive connect` | Connecter un partage UNC via --password-env ou --prompt interactif. | Aucune cible | `remote`; `--drive`; `--username`; `--password-env`; `--persistent`; `--prompt` | Réversible | `filedo shell drive connect \\server\share --drive Z: --password-env SHARE_PW --dry-run --json` |
| `shell drive disconnect` | Supprimer un lecteur mappé ou toutes les connexions d'un partage UNC. | Aucune cible | `target`; `--update-profile`; `--force` | Réversible | `filedo shell drive disconnect Z: --dry-run --json` |
| `shell clipboard read` | Lire texte ou liste CF_HDROP avec limites de taille et détection de secrets. | Aucune cible | `--format` (`auto`, `text`, `files`) - par défaut auto; `--secret-mode` (`warn`, `refuse`, `mask`) - par défaut warn | Lecture seule | `filedo shell clipboard read --format auto --json` |
| `shell clipboard write` | Écrire texte ou liste CF_HDROP avec limite, contrôle de secrets et drapeaux privés. | Aucune cible | `--text`; `--file`; `--format` (`auto`, `text`, `files`) - par défaut auto; `--secret-mode` (`warn`, `refuse`) - par défaut warn; `--private` | Réversible | `filedo shell clipboard write --text hello --dry-run --json` |
| `shell clipboard clear` | Vider le presse-papiers local avec tentatives bornées. | Aucune cible |  | Définitif | `filedo shell clipboard clear --dry-run --json` |

<!-- END GENERATED: command-reference -->

#### Raccourcis de la commande fill
| Commande | Équivalent | Objectif |
|----------|------------|----------|
| `filedo D: fill` | `filedo D: fill 100` | Remplir 100 Mo par défaut |
| `filedo D: f` | `filedo D: fill 100` | Forme courte |
| `filedo D: f del` | `filedo D: fill 100 del` | Avec suppression automatique |
| `filedo D: f d` | `filedo D: fill 100 delete` | Forme courte avec suppression automatique |

#### Raccourcis copy et wipe
| Commande | Équivalent | Objectif |
|----------|------------|----------|
| `filedo copy A B` | `filedo folder A copy B` | Commande générale de copie |
| `filedo A cp B` | `filedo A copy B` | Forme courte de copy |
| `filedo A w` | `filedo A wipe` | Forme courte de wipe |

### Modificateurs
| Drapeau | Objectif | Exemple |
|---------|----------|---------|
| `del` | Auto-suppression après opération | `filedo E: test del` |
| `nodel` | Conserver fichiers de test | `filedo C: speed 100 nodel` |
| `short` | Sortie brève seulement | `filedo D: speed 100 short` |
| `max` | Taille maximale (10GB) | `filedo C: speed max` |
| `old` | Garder le plus récent comme original (pour cd) | `filedo D:\Photos cd old del` |
| `new` | Garder le plus ancien comme original (pour cd) | `filedo E:\Photos cd new move F:\Dups` |
| `abc` | Garder le dernier alphabétiquement (pour cd) | `filedo C: cd abc` |
| `xyz` | Garder le premier alphabétiquement (pour cd) | `filedo C: cd xyz list dups.lst` |
| `-y`, `--yes` | Ignorer la demande de confirmation sur `cd`, `delete`, `move`, `compare del`, `clean` et `wipe` (pour `wipe`, les cibles dangereuses exigent toujours une confirmation interactive en console) | `filedo D:\Photos cd old del -y` |
| `--json` | Émettre exactement une ligne JSON exploitable par programme pour toute opération (sans bannière, sans fichier de rapport `compare`, en refusant toute invite avec le nom de l'option requise) | `filedo copy D:\Src E:\Dst --json` |
| `replace`, `--replace` | Autoriser `copy` (et ses variantes) ou `move` à remplacer des fichiers différents en envoyant la version précédente à la Corbeille avec un numéro d'annulation | `filedo copy D:\Src E:\Dst replace` |
| `--permanent`, `--no-undo` | Autoriser `delete`, `move`, `copy .. replace` (ou `replace-text` avec `--no-undo`) à agir de façon permanente quand la Corbeille ne peut pas recevoir l'opération | `filedo delete \\nas\share\old.tmp --yes --permanent` |
| `--turbo`, `--fastest` | Maximiser les threads, la mémoire et les tampons pour un débit optimal (incompatible avec `--background`) | `filedo copy D:\Src E:\Dst --turbo` |
| `--background`, `--bg` | Réduire la priorité CPU, E/S et mémoire pour laisser le PC réactif (incompatible avec `--turbo`) | `filedo copy D:\Src E:\Dst --background` |
| `--verified`, `--verify-write` | Vider les octets écrits sur le disque et relire hors cache OS (`FILE_FLAG_NO_BUFFERING`) pour vérifier le SHA-256 (distinct de `hash --verify`) | `filedo copy D:\Src E:\Dst --verified` |

---

## Commandes pour scripts et agents

`filedo query help` affiche les requêtes locales pour Windows et Git. `filedo query system --json` indique le numéro de build de Windows, la durée de fonctionnement, le nombre de processeurs logiques et la mémoire physique disponible. Les autres requêtes affichent la charge du processeur, les processus actifs, l’espace libre sur les lecteurs locaux, les périphériques présents et les derniers commits d’un fichier. L’historique utilise Git pour Windows et suit les renommages dans le répertoire de travail local. `filedo <fichier> info` donne les informations sur un fichier et `filedo sizes <dossier>` les tailles totales des dossiers.

Chaque opération en console (`list`, `sizes`, `hash`, `delete`, `move`, `undo`, `copy .. replace`, `replace-text`, `text-info`, `wait`, ainsi que `copy`, `compare`, `check`, `backup`, `restore`, `wipe`, `fdsec` et `vd`) accepte aussi `--json` pour une seule ligne de réponse unifiée, et `filedo commands --json` liste aussi bien les commandes transmises à la fenêtre que toutes les familles et opérations console.

Un script, une tâche planifiée, un raccourci ou un outil de développement peut demander quelque chose à la fenêtre FileDO **déjà lancée** avec `filedo <commande>`. La copie qui tourne déjà fait le travail et la commande se termine par sa réponse sous forme de code de sortie - aucune seconde copie ne s’ouvre. La liste complète est dans [`docs/CLI.md`](docs/CLI.md) ; elle est générée à partir du manifeste qu’affiche `filedo commands --json`.

| Commande | Ce qu’elle fait | Si aucune fenêtre ne tourne |
|----------|---------------------|-----------------------------|
| `filedo commands [--json]` | Liste toutes les commandes ; `--json` affiche le manifeste lui-même | Fonctionne quand même |
| `filedo version [--json]` | Nom du produit, version, version du jeu de commandes | Fonctionne quand même |
| `filedo status [--json]` | La fenêtre tourne-t-elle et est-elle prête : version, identifiant de processus, fenêtres ouvertes, exécutions en cours | Code 11 |
| `filedo show` | Met la fenêtre principale au premier plan | Démarre FileDO |
| `filedo quit [--stop-jobs]` | Ferme le FileDO en cours ; une exécution en cours fait refuser la commande (code 11), sauf si `--stop-jobs` arrête d’abord les exécutions | Rien à faire, code 0 |
| `filedo disk-manager show` | Met le Gestionnaire de disques au premier plan | Démarre FileDO avec le seul Gestionnaire de disques |
| `filedo settings show` | Ouvre la page des réglages | Démarre FileDO |
| `filedo tray start` | Démarre FileDO masqué, avec son icône de notification | Le démarre |
| `filedo job list [--json]` | Exécutions en cours et opérations en file d’attente ; aucun nom de fichier | Fonctionne quand même (d’après les fiches d’exécution) |
| `filedo job stop [--where all\|shell\|manager]` | Arrête les exécutions en douceur, comme le bouton Arrêter, et attend | Rien à arrêter, code 0 |
| `filedo job run [--place now\|line\|queue] -- <commande>` | Confie une commande FileDO à l’hôte des tâches du programme de la zone de notification et répond aussitôt avec son identifiant d’exécution | Démarre FileDO |
| `filedo job start --id <idExécution>` | Lance tout de suite une tâche en attente, sans attendre sa file | Code 11 |
| `filedo job continue --id <idExécution>` | Relance une tâche arrêtée comme une nouvelle exécution | Code 11 |
| `filedo job move --id <idExécution> --queue <nom>` | Déplace une tâche en attente dans une file nommée | Code 11 |
| `filedo job hold --queue <nom> [--off]` | Met en pause une file nommée pour qu’elle ne lance aucune tâche, ou la libère avec `--off` | Code 11 |

Codes de sortie (unifiés pour toutes les commandes) : 0 terminé, 1 la commande s’est exécutée mais l’opération a échoué, 2 non prouvé (non classé, délai dépassé ou arrêt brutal), 10 appel incorrect ou confirmation refusée, 11 ne tourne pas, cible absente ou occupé, 12 autorisation refusée ou confirmation interactive requise, 13 espace insuffisant, 14 panne d'E/S ou de nom de destination, 15 panne réseau, 16 arrêté, 20 mauvais mot de passe/altération, 21 conteneur endommagé, 22 non pris en charge, 23 transport indisponible, 24 conteneur occupé. Avec `--json`, toute opération répond par une seule ligne JSON unifiée (`command`, `verdict`, `exitCode`, `status`, `reason`, `message`) ; en mode texte, elle se termine par `Result: <commande> | <Verdict> (exit <N>[, reason: <r>])`.

Chaque commande du tableau ci-dessus est *sûre* (elle ne modifie que les fenêtres et les exécutions propres de FileDO et ne lit aucun de vos fichiers), sauf les cinq commandes job (`job run`, `job start`, `job continue`, `job move` et `job hold`), qui confient du travail à l’hôte des tâches et sont de la classe *quitte la machine*. Une commande de toute autre classe est refusée avec le code 12 tant que vous n’activez pas dans les réglages l’option **Permettre à d’autres programmes de demander à FileDO de travailler avec mes fichiers, l’écran, le presse-papiers ou le réseau** ; elle est désactivée tant que vous ne l’activez pas, et aucune commande ne la modifie. Les commandes passent par un canal local que seul votre propre compte Windows, dans votre propre session, peut atteindre - jamais par le réseau.

Les six commutateurs qu’appellent les scripts de build - `filedo_win.exe selftest run`, `help-pages build --out <dossier>`, `screens capture --out <dossier>`, `menu-icons write --out <dossier>`, `ui-drive run --out <dossier>` et `ui-showcase capture --out <dossier>` - sont aussi des commandes et s’exécutent dans leur propre processus.

Les outils et agents de développement peuvent lire `docs/CLI.md` et lancer `filedo commands --json` pour voir ce qu’on peut demander à FileDO ; l’état du produit, sans capture d’écran, vient de `filedo status`, `filedo job list` et `filedo vd status json`. Guide : [commandes pour scripts et agents](https://serzhyale.github.io/FileDO/fr/guides/commands.html).

`filedo run --sandbox light|strict|vm -- <programme>` exécute de façon isolée un programme auquel vous ne faites pas confiance, avec les dossiers que vous lui accordez (`--sandbox-ro`, `--sandbox-rw`) ; `vm` demande Windows Sandbox.

### FileDO comme serveur MCP pour les agents

`filedo mcp` lance FileDO comme serveur Model Context Protocol (MCP), pour qu’un programme agent effectue des opérations sur les fichiers et le système au moyen de FileDO. Il parle JSON-RPC sur stdin et stdout et fonctionne uniquement sous Windows, avec les versions de protocole 2026-07-28, 2025-11-25 et 2025-06-18. Le client doit trouver `filedo` : le paquet du Microsoft Store, le MSI et winget le placent dans le `PATH` ; avec le ZIP, indiquez le chemin complet de `filedo.exe`.

Dans Claude Code ou Codex, une seule commande suffit pour le connecter :

```
claude mcp add --scope user filedo -- filedo mcp
codex mcp add filedo -- filedo mcp
```

Les autres clients reprennent la même commande dans leurs réglages JSON :

```json
{ "mcpServers": { "filedo": { "command": "filedo", "args": ["mcp"] } } }
```

Avec beaucoup d’agents à la fois, `filedo gateway enable` permet à leurs serveurs de partager un seul moteur en arrière-plan et d’utiliser environ deux fois moins de mémoire ; c’est désactivé par défaut.

L’agent dispose de fonctions pour :

- les listes et les tailles de dossiers, les sommes de contrôle et la comparaison ;
- la recherche et la lecture de texte, y compris dans les archives zip, ainsi que la modification et l’écriture de fichiers texte ;
- la copie, le déplacement et la suppression (à l’unité ou par lots), l’annulation et l’attente d’un fichier, d’un processus ou d’un port ;
- les informations sur les fichiers, les processus actifs et l’historique de l’ordinateur enregistré par le service FileDOServ ;
- les journaux et paquets Android, les actions d’alimentation, les appareils et leurs réservations (baux) ;
- les exécutions en arrière-plan, les sessions gérées et les messages entre agents ;
- les requêtes système, les vérifications réseau, le contrôle des processus, les fichiers de données, les outils de fichiers, les archives, les tâches planifiées et les machines virtuelles ;
- l’ouverture de fichiers et de liens, les raccourcis, la Corbeille, les lecteurs réseau connectés et le presse-papiers (`desktop`, activé par défaut) ;
- après activation par un administrateur : les programmes externes, les chaînes à plusieurs étapes et quelques tâches d’administration via FileDO Service (`privileged`).

Les réponses sont en JSON. Avec `host`, les fonctions qui le prennent en charge s’exécutent sur un ordinateur Windows configuré via SSH ou sur un appareil Android via adb.

Avant de le connecter :

- **La suppression et le déplacement par MCP sont définitifs** - rien ne va dans la Corbeille. Il en va de même pour les fichiers que `copy` ou `copy_batch` écrasent avec `replace`, et pour le texte modifié par `replace_text` ou `write_text`. `undo` annule les exécutions lancées en ligne de commande qui ont utilisé la Corbeille ; les commandes d’une session d’agent ne l’utilisent pas, sauf si `FILEDO_NO_RECYCLE=0` est défini.
- **Le presse-papiers est ouvert à l’agent sans aucun réglage :** `desktop` peut le lire, l’écrire et le vider. Pour vider la Corbeille, il suffit du mot de confirmation que l’agent transmet lui-même.
- `delete`, `move` et `move_batch` exigent `yes`, et l’agent le transmet lui-même : FileDO ne demande rien à une personne. Ce sont les demandes d’autorisation de votre programme agent qui permettent à un humain d’approuver.
- L’exécution de programmes externes est désactivée tant qu’un administrateur ne l’active pas ; l’enregistrement d’une tâche planifiée suit la même règle.
- Les actions d’alimentation et les changements sur les machines virtuelles exigent dans les réglages l’option **Permettre à d’autres programmes de demander à FileDO de travailler avec mes fichiers, l’écran, le presse-papiers ou le réseau**, désactivée par défaut.

---

## Autres ordinateurs et appareils Android

Ajoutez un ordinateur dans `%LOCALAPPDATA%\FileDO\state\cli-settings.json` (`hosts` : `name`, `ssh`, dossiers `readOnly` facultatifs) et indiquez `--host <nom>` pour y lire, chercher, écrire, copier, déplacer, supprimer et annuler. `--from-host` et `--to-host` copient, déplacent et comparent entre ordinateurs ; un fichier copié est vérifié par SHA-256. L’autre ordinateur a besoin de FileDO et d’une connexion SSH par clé ; FileDO ne conserve aucun mot de passe et n’ouvre aucun port. Les dossiers listés en `readOnly` ne sont jamais modifiés à distance.

Un appareil Android, c’est `--host adb:<numéro de série>` avec votre propre `adb` : fichiers, processus, informations sur l’appareil, `android log`, `android packages` et mises à jour d’APK par-dessus l’installation - jamais de désinstallation ni d’effacement des données.

---

## FileDO Commander

FileDO Commander est un gestionnaire de fichiers à deux volets fourni avec FileDO, à la manière de Norton Commander et de Total Commander : vous choisissez fichiers et dossiers dans deux volets, et FileDO les copie, les déplace et les supprime, avec annulation (`Maj+Suppr` supprime définitivement). Il reprend les réglages de Total Commander après un aperçu et ne modifie rien dans Total Commander.

![La fenêtre de FileDO Commander avec deux volets de fichiers](msix/screenshots/commander-fr.png)

**Touches :** `F5` copier, `F6` déplacer, `F7` nouveau dossier, `F8` supprimer, `Ctrl+Maj+P` liste des commandes, `F1` aide - dans le schéma Total Commander ou Norton Commander.

**Historique et dossiers épinglés :** le bouton de la ligne du chemin (ou `Alt+Down`) liste les dossiers récents, et *Tout l’historique..* cherche dans les dossiers des deux volets. Un dossier épinglé depuis le menu `Ctrl+D`, le menu d’un onglet ou la fenêtre d’historique reste un bouton sous les onglets.

**Tâches :** les boîtes de copie et de déplacement (`F5`/`F6`) proposent *Démarrer*, *En arrière-plan* (une tâche d'écriture par disque ou partage) et *Mettre en file* (`F2`, files nommées) ; une bande de tâches sous les volets suit chaque tâche avec arrêt, reprise ultérieure et annulation par numéro d'exécution (`Ctrl+Z`), et FileDO dans la zone de notification conserve sur disque les tâches en cours et en attente après la fermeture de Commander. Une copie ou un déplacement lancé avec *Démarrer* et qui dure plus d’une seconde ouvre une fenêtre de progression avec une barre totale et, pour la plupart des copies, une ligne par fichier ; vous pouvez la désactiver dans la fenêtre ou dans les Paramètres, *Tâches et files d'attente*.

**Afficher et rechercher :** `F3` affiche les fichiers (même des journaux de plusieurs gigaoctets), `Ctrl+Q` un aperçu à côté des panneaux, `Ctrl+Shift+F1` les vignettes, `Alt+F7` cherche noms et texte, la liste de travail et la vue en branche (`Ctrl+B`) rassemblent des fichiers de nombreux dossiers - voir [afficher et rechercher](https://serzhyale.github.io/FileDO/fr/commander/view-and-search.html).

**Installation :** dans le programme d'installation et le MSI, *FileDO Commander* est un élément sélectionné par défaut, que l'on peut écarter. Il a son propre dossier, une entrée dans le menu Démarrer et la commande `filedo_commander` ; une icône sur le bureau et *Open in FileDO Commander* dans le menu des dossiers en sont des sous-éléments. Les paquets ZIP, winget et Microsoft Store le contiennent aussi.

**Tri, synchronisation et renommage multiple :** `Ctrl+Maj+D`, puis un chiffre déplace les fichiers sélectionnés vers l’une des dix destinations définies dans FastMediaSorter (`Maj` + chiffre copie, rien n’est remplacé) ; `Ctrl+M` renomme en groupe avec aperçu en direct, six modèles et correction facultative de disposition via CyrFlip, **Comparer les dossiers** vérifie le contenu par défaut et synchronise dans les deux sens vers la Corbeille, et **Trouver les doublons** passe les groupes en revue en arrière-plan avec une seule annulation - voir [trier, synchroniser et renommer](https://serzhyale.github.io/FileDO/fr/commander/sort-and-rename.html).

**Archives, conteneurs, téléphone et réseau :** ouvrez des archives comme des dossiers (zip directement par FileDO, 7z, rar, tar, gz et iso via 7-Zip, ou 7z et rar dans FastMediaSorter pour Windows sans 7-Zip), parcourez les conteneurs secrets `.fd-sec` protégés par mot de passe et les disques virtuels `.fdd`, accédez aux partages réseau et à un téléphone Android relié par câble, et travaillez avec tous vos appareils via le serveur d'échange et Google Drive - voir [archives, conteneurs, téléphone et réseau](https://serzhyale.github.io/FileDO/fr/commander/archives-phone-network.html). Associez vos propres PC avec un code QR, un fichier d'association ou un code à 6 chiffres ; chacun reçoit son bouton sur la barre des lecteurs. Un PC associé en mode **Personnel** ouvre ses lecteurs à vos autres appareils associés, en lecture et en écriture, et exécute leurs commandes sans demander ; le mode **Strict** rétablit les demandes de confirmation.

**Extensions :** vous pouvez écrire les vôtres - un nouvel emplacement, de nouvelles colonnes, une visionneuse ou une action, sous forme d'un programme à part, dans n'importe quel langage, que vous seul installez : voir [écrire une extension](https://serzhyale.github.io/FileDO/fr/commander/add-ons.html).

**En savoir plus :** [FileDO Commander sur le site du produit](https://serzhyale.github.io/FileDO/fr/commander/) - premiers pas, touches, tâches, réglages, [vos propres fonctions](https://serzhyale.github.io/FileDO/fr/commander/own-functions.html) et [vos programmes s'illuminent](https://serzhyale.github.io/FileDO/fr/commander/your-programs.html).

---

## Application GUI

Guide : [Utiliser la fenêtre FileDO (GUI)](https://serzhyale.github.io/FileDO/fr/guides/gui-command-builder.html).

**FileDO GUI** (`filedo_win.exe`) - une fenêtre WPF écrite en VB.NET : à gauche une colonne de tâches, et pour chaque tâche une page numérotée - ce qu'on traite, quels paramètres, puis vérification et exécution - plus une page **«Commande»**, le constructeur expert, qui assemble et exécute n'importe quelle commande FileDO, et une page **«À propos des opérations»**, qui explique chaque opération en mots simples :

- **Sélection visuelle de cible** avec boutons radio (Périphérique/Dossier/Réseau/Fichier)
- **Menu déroulant d'opérations** sur la page «Commande» (Info, Vitesse, Remplissage, Test, Nettoyage, Vérification des doublons) ; **«Parcourir les commandes..»** à côté de la liste ouvre une fenêtre qui présente toutes les opérations en six groupes - «Vérifier», «Ranger», «Copie», «Effacer», «Protéger», «Outils et Explorateur» - avec une ligne de description chacune ; **«Utiliser cette commande»**, ou un double-clic, place l'opération dans la liste, et **«Descriptions complètes»** ouvre la page «À propos des opérations» sur cette opération
- **La fenêtre se souvient de ce que vous avez utilisé**, d'une session à l'autre : les dossiers que vous choisissez et sur lesquels vous travaillez (la cible et l'endroit du résultat, qui a son propre sélecteur de dossier à côté de son champ), les commandes lancées - **«Récents..»** sur la page «Commande» liste les 12 dernières et en remet une sur la ligne de commande - ainsi que l'opération, la cible et l'endroit du résultat où la page «Commande» a été laissée ; **«Oublier les commandes et dossiers récents»** dans ce menu efface tout. Une exécution gardée hors de l'historique avec `nohist`, une ligne qui porte un mot de passe et toute exécution tant que l'historique est désactivé dans les Réglages ne sont jamais retenues, et les options non plus
- **Page «À propos des opérations»** dans la colonne de tâches, à côté de «Commande» : chaque opération avec son nom et une ligne de description ; un clic sur le nom ouvre le texte complet en mots simples - ce qu'elle fait, quand l'utiliser et ce qu'elle change - avec un exemple de ligne de commande, et le champ de recherche en haut (Ctrl+F) réduit la liste par nom ou par n'importe quel mot des descriptions ; une opération qui supprime, écrase, formate ou demande les droits d'administrateur le dit clairement, et **«Utiliser cette commande»** ouvre la page «Commande» avec cette opération choisie
- **Une page par tâche** dans la fenêtre par défaut - capacité, vitesse, informations, vérification des fichiers endommagés, sondage direct, récupération, doublons, comparaison, nettoyage, copie, remplissage, effacement, les trois tâches des fichiers secrets et la paire de sauvegarde (sauvegarder, restaurer) - chacune portant toutes les options que la CLI accepte pour elle, y compris les vingt-neuf options de `check`
- **Saisie de paramètres** avec validation
- **Aperçu de commande en temps réel** sur la page «Commande», montrant la commande CLI équivalente
- **Bouton parcourir** pour sélection facile du chemin
- **Suivi du progrès** avec sortie en temps réel
- **Exécution en un clic** avec affichage de la sortie
- **Page «À propos»** : à quoi sert FileDO, version, auteur et liens vers l'aide, l'index de tous les sujets, le site, toutes les versions avec leurs téléchargements et mises à jour, le code source, la page d'assistance, le suivi des problèmes, la page de confidentialité, le texte de la licence et les autres outils de l'auteur, ainsi que le programme associé Fast Media Sorter and Sharing et à quoi il sert. La fenêtre de réglages du Gestionnaire de disques a les mêmes pages «Réglages» et «À propos», à un clic l'une de l'autre
- **Envoyer les logs à l'auteur** - l'unique bouton de cette page regroupe les logs FileDO trouvés sur cette machine dans un seul zip, ouvre le dossier avec le fichier sélectionné, place son chemin dans le presse-papiers et ouvre votre programme de messagerie avec l'adresse et l'objet déjà remplis. Vous voyez d'abord le zip, et rien n'est envoyé avant que vous envoyiez le message vous-même

```bash
# À côté de filedo.exe dans le zip portable
filedo_win.exe          # Interface Windows GUI
```

Les pages **«Protéger»** traitent les fichiers secrets `.fd-sec` - rendre un fichier secret, récupérer l'original, ou l'ouvrir sans le décompresser. Le mot de passe est masqué et n'entre jamais dans une ligne de commande. Donner directement un chemin `.fd-sec` à la fenêtre l'ouvre sur la page de ce conteneur (`filedo_win.exe C:\a\x.fd-sec`); un double-clic dans l'Explorateur ne passe pas du tout par la fenêtre - il exécute **Unsecure and start** dans la console, comme décrit plus haut. «Historique», «Réglages» et «À propos» ont leurs propres pages; l'ancienne fenêtre constructeur de commandes est retirée, et une ligne de commande écrite à la main se saisit sur la page **«Commande»**. Le **Gestionnaire de disques** - une seconde fenêtre pour les disques virtuels, ouverte par **Ctrl+Shift+D**, le bouton en haut à droite ou `filedo_win.exe --disks` - est décrit dans la section *Disques virtuels* plus haut.

**Fonctionnalités :**
- Construit comme fenêtre WPF en VB.NET pour une expérience native Windows
- Validation automatique des commandes et vérification des paramètres
- Affichage de sortie en temps réel avec codage couleur
- Intégration avec l'application CLI principale

---

## Fonctionnalités Avancées

### Traitement par Lots
Créez `commands.txt` :
```text
# Vérifier plusieurs périphériques
device C: info
device D: test del
device E: speed 100
folder C:\temp clean
```

Exécutez : `filedo from commands.txt`

Codes de sortie (toutes les opérations) : **0 réussi ou terminé (aussi fermeture propre du bac à sable `reveal`), 1 défaut trouvé ou échec, 2 vérification impossible (aucune classe plus précise, délai expiré, plantage), 10 appel incorrect ou confirmation refusée, 11 cible introuvable ou non prête, 12 accès, droits ou confirmation interactive en console refusés, 13 espace ou ressources insuffisants, 14 panne matérielle, d'E/S ou de nom de destination, 15 panne réseau ou de partage, 16 arrêté avant la fin, 20 mauvais mot de passe ou altération, 21 conteneur endommagé, 22 format ou fonction non pris en charge, 23 transport de disque virtuel indisponible, 24 conteneur de disque virtuel occupé.** Un défaut trouvé avant un arrêt reste 1 ; dans un lot (`from`), `20`/`21` deviennent `1` et les autres `20-24` deviennent `2`. Toute opération répond à `--json` dans une forme unifiée (`command`, `verdict`, `exitCode`, `status`, `reason`, `message`) et affiche en mode texte `Result: <commande> | <Verdict> (exit <N>[, reason: <r>])`.

### Suivi d'Historique
```bash
filedo hist              # Afficher les 10 dernières opérations avec verdict, code de sortie et motif
filedo history           # Afficher l'historique des commandes
# history.json enregistre command, targetKind, exitCode, verdict, reason et success pour toutes les opérations
```

### Support d'Interruption
```bash
# Toutes les opérations longues supportent l'interruption Ctrl+C
# Annulation gracieuse avec nettoyage
# Interruption contextuelle aux points optimaux
```

### Opérations Réseau
```bash
# Partages SMB et lecteurs réseau
filedo \\server\backup speed 100
filedo \\nas\storage test del
filedo network \\pc\share info
```

### Comparaison de dossiers & Nettoyage

`compare <source> <target> --strict` vérifie que les arborescences correspondent : mêmes chemins relatifs, tailles et heures de modification donnent `Passed` (code 0) ; une différence donne `Failed` (code 1) ; une comparaison incomplète donne `Not proven` (code 2). Ajoutez `--by-hash` pour comparer les paires de même taille par contenu plutôt que par date. Un simple `compare` signale toujours les différences avec `Done` (code 0) ; `--strict` ne peut pas être combiné avec une suppression. Les deux modes publient `onlyInSource`, `onlyInTarget`, `differentFiles`, `sameFiles`, `totalSource` et `totalTarget` dans le résultat de `--events`. Pour `check`, `--max-files N` lit au maximum N fichiers (0 signifie sans limite) ; `--resume` se termine avec `Passed` (code 0) lorsque chaque fichier admissible possède une entrée inchangée dans la liste des fichiers bien lus : `checkedFiles = 0`, et `skippedGoodFiles` compte les fichiers vérifiés auparavant.

```bash
# Comparer deux dossiers et enregistrer un rapport
filedo compare D:\Data E:\Backup

# Comparer et supprimer (demande d'abord ; les fichiers vont à la Corbeille : filedo undo <numéro>)
# Là où la Corbeille ne peut pas les prendre (clé USB, carte SD, partage réseau), ajoutez --permanent - sans retour
filedo cmp D:\Data E:\Backup del source  # supprimer dans Source si présent dans Target
filedo cmp D:\Data E:\Backup del target  # supprimer dans Target si présent dans Source
filedo cmp D:\Data E:\Backup del old     # supprimer le plus ancien (mtime), égal: ignorer
filedo cmp D:\Data E:\Backup del new     # supprimer le plus récent (mtime), égal: ignorer
filedo cmp D:\Data E:\Backup del small   # supprimer le plus petit, égal: ignorer
filedo cmp D:\Data E:\Backup del big     # supprimer le plus grand, égal: ignorer
 
# Qualificateur de côté (facultatif)
filedo cmp D:\Data E:\Backup del small source  # seulement si le plus petit est côté Source
filedo cmp D:\Data E:\Backup del big target    # seulement si le plus grand est côté Target
filedo cmp D:\Data E:\Backup del old target    # seulement si le plus ancien est côté Target
filedo cmp D:\Data E:\Backup del new source    # seulement si le plus récent est côté Source
filedo cmp D:\Data E:\Backup del source --yes  # sans question (scripts); les vérifications restent
```

Notes: appariement par chemin relatif; `del source` et `del target` ne suppriment une paire que si la taille et l'heure de modification concordent (`--by-hash` : même contenu ; `--allow-mismatch` : toute paire) - une paire qui diffère est signalée et conservée; deux écritures du même dossier, ou un dossier contenu dans l'autre, sont refusées; chaque règle de suppression indique d'abord le nombre de fichiers et le mode, puis demande `(y/N)` - `--yes` (ou `-y`) saute la question, jamais une vérification, et sans réponse (stdin fermé, script) rien n'est supprimé et le code de sortie est 10; mtime pour old/new; Windows insensible à la casse, la suppression utilise le vrai nom du fichier; ce qui n'a pu être lu ou supprimé termine avec le code 2; logs: compare_report_*.log, delete_report_<mode>_*.log.

### Sortie exploitable par programme (`--json`)

Ajoutez `--json` à toute opération console (`copy`, `compare`, `info`, `list`, `sizes`, `hash`, `delete`, `move`, `undo`, `replace-text`, `text-info`, `wait`, `check`, `backup`, `restore`, `wipe`, `fdsec`, `vd`, `query`) pour obtenir sur stdout exactement une ligne JSON (`schemaVersion`, `command`, `status`, `verdict`, `exitCode`, `reason`, `message`, `numbers`, `items`, `moreItems`, `data`) sans bannière ni progression. `compare --json` ne crée aucun fichier `compare_report_*.log` dans le dossier courant, les invites interactives refusent proprement en nommant l'option requise (`needs-confirmation` ou `needs-person`), `reveal --json` exige `--stop-file`, et `filedo commands --json` publie le manifeste complet avec toutes les opérations console.

```bash
filedo copy D:\Src E:\Dst --json
filedo compare D:\Data E:\Backup --strict --json
filedo commands --json
```

### Inspection de fichiers, tailles de dossiers et sommes de contrôle

`list`, `sizes` et `hash` lisent les répertoires et les octets des fichiers sans rien modifier (seul `hash --write <fichier>` écrit la liste demandée ; pour réécrire des fichiers sur place avec un nouveau SHA-256, utilisez `rehash`). Pour `list`, `sizes`, `hash`, `text-info` et `wait`, une lettre seule (`D`) désigne un lecteur (`D:\`), alors que `copy` et `compare` la traitent comme un nom de dossier. Tout sous-dossier ou fichier illisible est nommé dans `data.unreadable` (`data.incomplete: true`) et renvoie un code non nul au lieu d'un total incomplet présenté comme entier.

```bash
filedo list D:\Work --name "*.log" --newer 2h --min-size 1M --sort size --limit 20
filedo sizes D:\Work --depth 2 --limit 15
filedo hash D:\Release\app.zip --expect <sha256>
filedo hash D:\Release --algo sha1 --write D:\Release\SHA1SUMS.txt
filedo hash D:\Release --check D:\Release\SHA1SUMS.txt --json
```

### Suppression, déplacement et remplacement annulables

Dans une console ordinaire, `delete`, `move` et `copy .. replace` (ou `--replace`) déplacent les fichiers supprimés ou remplacés vers la Corbeille Windows et renvoient un numéro d'annulation appuyé sur un journal résistant aux pannes dans `%LOCALAPPDATA%\FileDO\state\undo\`. La durée et la limite de taille suivent les réglages de la Corbeille Windows ; FileDO ne gère aucun stockage séparé. Quand la Corbeille ne peut pas accepter l'opération (partage réseau, Corbeille désactivée ou volume dépassant la limite Windows), FileDO s'arrête avant toute modification sauf si `--permanent` (ou `--no-undo`) est indiqué. `undo list` affiche les opérations récentes, et `undo <run-id>` restaure sans écraser de fichier conflictuel plus récent tout en listant les éléments vidés de la Corbeille (code 2). Les racines de lecteur et de partage, Windows, Program Files et le profil utilisateur restent protégés ; `wipe` reste définitif. Dans une session d’agent IA ou de robot détectée, ces commandes suppriment et écrasent définitivement, sans annulation ; définissez `FILEDO_NO_RECYCLE=0` ou passez `--origin owner` pour garder l’annulation.

```bash
filedo copy D:\Src E:\Dst replace
filedo move D:\Inbox\report.pdf to D:\Archive --yes
filedo delete D:\Temp\old.log --yes
filedo undo list
filedo undo 14
```

### Remplacement exact de texte et inspection d'encodage

`replace-text` lit l'ancien et le nouveau texte depuis `--old-file`/`--new-file` ou `--pairs <json>` (sans perte de guillemets en console), préserve encodage, BOM, fins de ligne et saut de ligne final, exige par défaut une occurrence exacte (`--expect <N|all>`), prend en charge `--dry-run`, refuse les fichiers binaires, les comptes inattendus, le vidage d'un fichier non vide (`--allow-empty`) et la réduction > 50% sur les fichiers >= 32 o (`--allow-shrink`/`--max-shrink`), et valide les modifications multi-fichiers de manière atomique tout-ou-rien, dans une console ordinaire avec annulation via la Corbeille (`--no-undo` sans Corbeille). `text-info` signale encodage, BOM, fins de ligne, `--only-mixed` et `--only-issues` sans écrire sur disque.

```bash
filedo text-info D:\Repo --only-mixed --only-issues
filedo replace-text D:\Cfg\app.ini --old-file old.txt --new-file new.txt --dry-run
filedo replace-text D:\Repo\a.txt D:\Repo\b.txt --pairs D:\pairs.json --expect all --json
```

### Attente de fichiers, journaux et processus

`wait` exige `--timeout <dur>` et s'arrête dès qu'une condition est remplie : `--exists`, `--absent`, `--stable [<dur>]` (défaut `2s`), `--unlocked` (nomme les processus détenteurs via Windows Restart Manager), `--contains <text>` répétable (OU logique ; lit les lignes ajoutées depuis le début de l'attente ou depuis le début du fichier avec `--from-start`) ou `--pid <N>` (renvoie le code de sortie du processus ; répétez-le pour attendre la fin de plusieurs processus, ou ajoutez `--any` pour vous arrêter au premier qui se termine). Avec `--port`, `--while-pid <N>` met fin à l’attente si ce processus se termine avant, et `--listen-pid <N>` attend que ce processus écoute sur un port TCP et le nomme. Les lecteurs locaux utilisent les notifications du système et les partages réseau interrogent chaque seconde (`--poll <dur>`). L'expiration renvoie le code `2` (`Not proven`) avec `lastState` ; Ctrl+C ou `--stop-file` renvoie `16`.

```bash
filedo wait D:\Out\installer.msi --stable 3s --unlocked --timeout 2m
filedo wait D:\Out\build.log --contains "BUILD SUCCEEDED" --contains "BUILD FAILED" --timeout 10m --json
filedo wait --pid 4812 --timeout 5m --json
```

---

## Notes Importantes

> **Détection de Fausse Capacité** : Crée 100 fichiers (1% de capacité chacun) avec **support d'interruption contextuelle**. Utilise des motifs de vérification aléatoires modernes et une gestion optimisée des buffers pour une détection fiable.

> **Interruption Améliorée** : Toutes les opérations longues supportent **l'annulation gracieuse Ctrl+C** avec nettoyage automatique. Vérifications d'interruption contextuelle aux points optimaux pour une réactivité immédiate.

> **Effacement** : `fill <taille> del` écrase l'espace libre avec gestion optimisée des buffers et écriture contextuelle, pour compliquer la récupération.

> **Fichiers de Test** : Crée des fichiers `FILL_*.tmp` et `speedtest_*.txt`. `clean` supprime seulement ceux que FileDO a écrits - avec ses noms et son contenu, rien d'autre - après les avoir listés et avoir demandé ; `--yes` répond à la question.

> **Packages partagés** : `fileduplicates` (détection des doublons), `fsx` (identité des chemins et écriture atomique sans remplacement) et `statedir` (la racine d'état, `%LOCALAPPDATA%\FileDO\state`).

---

## Exemples par Cas d'Usage

<details>
<summary><b>Vérification d'Authenticité USB/Carte SD</b></summary>

```bash
# Test rapide avec nettoyage
filedo E: test del

# Test détaillé, garder fichiers pour analyse
filedo F: test

# Vérifier d'abord les infos du disque
filedo E: info
```
</details>

<details>
<summary><b>Benchmark de Performance</b></summary>

```bash
# Test rapide 100MB
filedo C: speed 100 short

# Test de performance maximum (10GB)
filedo D: speed max

# Test de vitesse réseau
filedo \\server\backup speed 500
```
</details>

<details>
<summary><b>Effacement</b></summary>

```bash
# Remplir l'espace libre de fichiers de test de 5000 Mo chacun, puis les supprimer
filedo C: fill 5000 del

# Nettoyer les fichiers de test existants
filedo D: clean

# Avant mise au rebut du disque : écraser tout l'espace libre avec des fichiers de 1000 Mo, puis les supprimer
filedo E: fill 1000 del
```
</details>

<details>
<summary><b>Recherche et Gestion des Doublons</b></summary>

```bash
# Trouver doublons dans le répertoire courant
filedo . check-duplicates

# Trouver et supprimer anciens doublons (avec une question par fichier)
filedo D:\Photos cd old del

# La même chose sans question par fichier
filedo D:\Photos cd old del -y

# Trouver et déplacer nouveaux doublons vers sauvegarde
filedo E:\Photos cd new move E:\Backup

# Sauvegarder liste de doublons pour traitement ultérieur
filedo D: cd list duplicates.lst

# Traiter liste sauvegardée avec action spécifique
filedo cd from list duplicates.lst xyz del
```
</details>

---

## Détails Techniques

### Architecture
- **Design Modulaire** : Séparé en packages spécialisés pour une meilleure maintenabilité
- **Opérations Contextuelles** : Toutes les opérations longues supportent l'annulation gracieuse
- **Interface Unifiée** : Interface commune `Tester` pour tous les types de stockage
- **Optimisation Mémoire** : Opérations de streaming avec gestion optimisée des buffers
- **Multi-plateforme** : Support principal Windows avec base de code Go portable

### Structure des Packages
```
FileDO/
├── main.go                    # Point d'entrée de l'application
├── fsx/                      # Identité des chemins et écriture atomique
├── statedir/                 # Emplacement des fichiers d'état (%LOCALAPPDATA%\FileDO\state)
├── fileduplicates/           # Gestion des doublons de fichiers
│   ├── types.go              # Interfaces de détection de doublons
│   ├── duplicates.go         # Logique principale des doublons
│   ├── duplicates_impl.go    # Détails d'implémentation
│   └── worker.go             # Traitement en arrière-plan
├── filedo_wpf/              # Application GUI VB.NET
│   ├── FileDOGUI.sln        # Solution Visual Studio
│   ├── Program.vb           # Point d'entrée; la fenêtre est ShellForm.vb
│   └── bin/                 # Exécutable GUI compilé
├── command_handlers.go       # Gestion des commandes
├── device_windows.go         # Opérations sur périphériques
├── folder.go                 # Opérations sur dossiers
├── network_windows.go        # Opérations sur stockage réseau
├── interrupt.go              # Gestion des interruptions
├── progress.go               # Suivi du progrès
├── main_types.go             # Définitions de types héritées
├── history.json              # Historique des opérations
└── hash_cache.json           # Cache des hachages pour doublons
```

### Fonctionnalités Clés
- **InterruptHandler Amélioré** : Interruption thread-safe avec support contextuel
- **Gestion Optimisée des Buffers** : Redimensionnement dynamique des buffers pour performance optimale
- **Tests Complets** : Détection de fausse capacité avec vérification aléatoire
- **Détection de Doublons** : Comparaison de fichiers basée sur SHA-256 avec mise en cache, et vérification octet par octet avant toute suppression ou tout déplacement
- **Traitement par Lots** : Exécution de scripts avec gestion d'erreurs
- **Tenue d'Historique** : Suivi d'opérations basé sur JSON

---

## Historique des Versions

**v2612300330** (Actuelle)
- **Vos propres appareils dans FileDO Commander** : un autre PC Windows s'associe par un code QR, un fichier d'association à usage unique ou un code à 6 chiffres, sans adresse de serveur ni mot de passe (le serveur d'échange doit prendre en charge l'association). Les ordinateurs associés sont à côté de vos lecteurs, avec leur nom, leurs lettres et leur espace libre ; **Mes appareils** montre qui est en ligne et retire un appareil. Deux ordinateurs associés copient directement de l'un à l'autre quand les deux le peuvent, et un fichier copié depuis un autre appareil garde sa date.
- **Ce que peut faire un ordinateur associé** : un PC associé commence en mode **Personnel** : tant que FileDO Commander est ouvert et connecté, vos propres appareils associés y exécutent des commandes sans question et voient ses lecteurs fixes et amovibles, les magasins de mots de passe et de clés restant fermés. La fenêtre des dossiers proposés retire un lecteur ou le met en lecture seule, et **Strict** dans **Paramètres** > **Lecteurs et réseau** ramène le tableau des autorisations et les questions.
- **FileDO Commander plus pratique** : une longue copie affiche une fenêtre de progression ; les menus ont des icônes et se regroupent quand la place manque ; le menu du clic droit contient toutes les commandes de fichiers avec leurs touches ; les boutons de la barre se modifient sur place ; `Ctrl` + molette change la taille des lignes et des icônes ; le clavier et les lecteurs d'écran atteignent les boutons des lecteurs. Le premier démarrage demande seulement s'il faut reprendre les réglages de Total Commander, et cette reprise permet maintenant de choisir quoi prendre et s'annule entièrement.
- **FileDO Commander plus rapide** : il démarre plus tôt, et la recherche par nom, la taille des dossiers, le tri, le filtre, la vue en branche, les vignettes, le renommage multiple et les archives répondent plus vite dans les grands dossiers. Les volets ouverts sur un dossier réseau s'actualisent tout seuls.
- **Autres ordinateurs et téléphones en ligne de commande** : `--host <nom>` exécute les commandes de fichiers sur un autre ordinateur Windows par SSH, `--from-host` et `--to-host` copient, déplacent et comparent entre ordinateurs avec contrôle SHA-256, et `--host adb:<numéro de série>` travaille avec les fichiers, les journaux et les paquets d'un appareil Android. Rien n'est accessible tant que vous n'avez pas inscrit les ordinateurs dans `cli-settings.json` ; un dossier marqué en lecture seule y refuse toute modification à distance.
- **Archives sans 7-Zip** : `archive list`, `extract` et `test` lisent 7z, rar et cbr, même solides, en plusieurs volumes ou auto-extractibles, et décompressent un fichier `.gz` seul ; les archives avec mot de passe sont refusées. `find-text --in-archive` cherche dans les fichiers zip, et `archive extract --reject-links --max-ratio` refuse un zip dangereux avant toute écriture.
- **Recherche, texte et listes** : `find-text` montre les lignes autour d'un résultat, cherche à travers les sauts de ligne, compte, répond par pages, filtre par type de fichier et respecte `.gitignore` ; `read-text` garde ou écarte des lignes ; `write-text --expect-version` refuse d'écraser un fichier modifié depuis sa lecture ; `list` ajoute des sommes de contrôle ou une seule empreinte de toute l'arborescence ; `copy --map-from` copie une liste de fichiers, chacun vers son propre chemin, avec une seule annulation.
- **Nouvelles commandes** : `power` éteint, redémarre, met en veille ou réveille un ordinateur ; `shell` travaille avec les raccourcis, la Corbeille, les lecteurs réseau et le presse-papiers ; `ping` ; `antivirus` montre et règle les exclusions Microsoft Defender de FileDO lui-même, aussi dans les **Paramètres** ; `exchange` gère vos appareils associés ; `run --sandbox` lance un programme non fiable de façon isolée ; `query neighbors` liste les appareils du réseau local que cet ordinateur connaît.
- **Pour les agents IA** : `filedo mcp` donne aux programmes agents les commandes de FileDO sous forme de fonctions au lieu d'une ligne de commande. Nouveautés : travail en arrière-plan, lots, lecture dans les archives, travail avec un autre ordinateur ou un téléphone, messages entre agents, réservation d'appareils et refus d'écraser un fichier modifié depuis que l'agent l'a lu. L'exécution de programmes, de scripts et de tâches d'administration reste désactivée tant qu'un administrateur ne l'active pas.
- **Service FileDO** : un service Windows facultatif pour x64 répond aussitôt sur les grands dossiers, les processus passés et les dossiers modifiés. C'est un téléchargement à part sur GitHub, `FileDOServ-<version>-x64.msi` ; il ne fait pas partie du programme d'installation, du ZIP, de winget ni du Microsoft Store.
- **Vitesse** : un fichier de plus de 16 Mo copié à l'intérieur d'un même Dev Drive ou volume ReFS l'est presque instantanément et ne prend pas de place en plus sous Windows 11 24H2 et versions ultérieures ; les deux fichiers partagent leurs blocs, ce n'est donc pas une copie de sécurité. Les commandes courtes, les recherches, la copie de grands dossiers et la création de zip sont plus rapides.
- **Plus sûr** : `query git` ne lance plus les programmes nommés dans les réglages d'un dépôt ; la suppression définitive d'un dossier ne peut plus être détournée hors du dossier par un lien substitué ; l'annulation lancée en administrateur refuse un journal d'annulation falsifié ; les bibliothèques et le compilateur Go sont mis à jour contre des failles connues.
- **Corrigé** : `find-text` signale un fichier ignoré parce que trop grand au lieu de répondre « aucun résultat » ; un programme qui retient le presse-papiers ne bloque plus FileDO Commander ; les exécutions interrompues de `touch` et `attrib` peuvent être annulées ; `copy --resume` remarque une source modifiée sur place ; les fenêtres tiennent sur les écrans petits ou très agrandis ; les fichiers d'un zip ont la même date que dans l'Explorateur Windows.
- **Modifié - vérifiez vos scripts** : dans la session d'un agent IA ou d'un robot et par `filedo mcp`, les fichiers supprimés et écrasés ne passent pas par la Corbeille et ne peuvent pas être récupérés (`FILEDO_NO_RECYCLE=0` rétablit l'annulation pour les exécutions en ligne de commande) ; votre propre ligne de commande et FileDO Commander fonctionnent comme avant. Un chemin à la syntaxe incorrecte renvoie le code de sortie 10 au lieu de 11, et le déplacement sur un fichier existant sans `--replace` répond `conflict`.

**v2612260100** (Précédente)
- **Nouveau programme - FileDO Commander** : un gestionnaire de fichiers à deux volets, dans l'esprit de Norton Commander et de Total Commander, accompagne désormais FileDO. La copie, le déplacement et la suppression sont faits par FileDO, avec annulation, et les touches suivent le schéma de Total Commander ou de Norton Commander. Après un aperçu, il peut reprendre vos réglages de Total Commander sans rien y modifier. Dans le programme d'installation, c'est un élément que l'on peut décocher ; les paquets ZIP, winget et Microsoft Store le contiennent aussi.
- **Vues de colonnes, couleurs et extensions dans FileDO Commander** : 14 vues de colonnes (`Ctrl+1..0`, `Ctrl+Shift+1..4`) remplies en arrière-plan, une liste ordonnée et modifiable de règles de couleur des fichiers, l'export de jeu de couleurs avec alertes de contraste et les couleurs de Far Manager, vos propres extensions dans un processus à part, les actions déclarées par vos programmes, des indicateurs facultatifs dans la barre de titre et une nouvelle lecture des réglages de Total Commander qui ne montre que les changements.
- **Affichage et recherche dans FileDO Commander** : visionneuse `F3`, aperçu rapide, vignettes, recherche dans les fichiers, liste de travail et vue en branche.
- **Tri et arborescence dans FileDO Commander** : une barre **Trier vers** montre les dix destinations de FastMediaSorter ; `Ctrl+Shift+D` puis un chiffre déplace (`Shift` + chiffre copie) sans rien remplacer ; `Alt+F10` ouvre une arborescence, et les fichiers glissés d'un volet sur un dossier ou une destination de tri y sont déplacés, jamais par-dessus un fichier existant (`Ctrl+Z` annule).
- **Renommage multiple, comparaison de dossiers et doublons dans FileDO Commander** : `Ctrl+M` renomme en groupe avec masques, métadonnées, six modèles, correction facultative de disposition via CyrFlip et aperçu en direct avec détection des conflits ; **Comparer les dossiers** compare le contenu par défaut (ou rapidement taille et date) et synchronise dans les deux sens via la Corbeille en une seule tâche atomique ; **Trouver les doublons** analyse en arrière-plan et garde une copie par groupe selon la date, le dossier ou un choix manuel, en envoyant le reste à la Corbeille avec une seule annulation (`Ctrl+Z`).
- **FileDO Commander - tâches, arrière-plan et files** : les boîtes de copie et de déplacement (`F5`/`F6`) lancent des tâches via **Démarrer**, **En arrière-plan** (files d'écriture par disque) ou **File** nommée (`F2`), avec une bande de tâches sous les volets, l'arrêt avec reprise ultérieure, les listes de conflits en fin d'exécution, les outils FileDO sur la sélection, l'annulation par numéro d'exécution (`Ctrl+Z`) et la conservation de la file sur disque dans la zone de notification de FileDO afin que les tâches en cours et en attente survivent à la fermeture de Commander et s'arrêtent à un point sûr lors des mises à jour (les tâches administrateur ne démarrent jamais sans l'utilisateur).
- **FileDO Commander - archives, conteneurs, téléphone et réseau** : ouvrez des archives comme des dossiers (zip directement par FileDO ; 7z, rar, tar, gz et iso via 7-Zip, ou 7z et rar dans FastMediaSorter pour Windows sans 7-Zip), compressez et décompressez (`Alt+P`/`Alt+F5`, `Alt+U`, `Alt+F9`), parcourez les conteneurs `.fd-sec` protégés par mot de passe (le mot de passe reste en mémoire uniquement tant que le conteneur est ouvert) et montez ou ouvrez des disques virtuels `.fdd` depuis le menu des lecteurs (la version Microsoft Store ne monte pas les disques), accédez aux partages réseau (y compris les appareils d'IP Manager et le réveil des ordinateurs en veille) ainsi qu'à un téléphone Android relié par câble avec **Reçus**, et travaillez avec tous vos appareils via le serveur d'échange et Google Drive (dossiers des appareils, envoi et réception de fichiers, presse-papiers partagé, publication de dossiers et commandes à distance en option - toutes deux désactivées par défaut), avec nettoyage des copies temporaires à la fermeture et à la sortie.
- **FileDO Commander au quotidien** : les coins de la barre du bas peuvent montrer la charge du réseau, du disque, du processeur et de la mémoire, les fichiers copiés en attente ou vos propres boutons ; le changement d'espace de travail (`Ctrl+Shift+E`) rappelle les onglets des deux volets enregistrés sous un nom de tâche ; **Analyser l'espace disque** classe dossiers et fichiers par taille et montre ce qui a grossi depuis la dernière fois ; des outils calculent des sommes de contrôle, découpent et rassemblent de gros fichiers et déplacent le dossier TEMP vers un autre lecteur. **Statistiques et journaux** compte votre usage sur cet ordinateur seulement et peut être désactivé.
- **Nouveautés de la fenêtre** : **Vérifier un nouveau lecteur** réunit les données, la santé, la vitesse et la capacité d'un nouveau lecteur en un seul verdict et enregistre un rapport pour le vendeur ; les **Jeux de sauvegarde** gardent une liste nommée de dossiers et de fichiers, la mettent dans un seul zip ou un `.fd-sec` scellé et remettent les fichiers à leur ancienne place ou ailleurs ; **Supprimer les fichiers anciens ou en trop** allège un dossier de cache ou de journaux selon l'âge, le nombre ou la taille, après un aperçu ; la page des fichiers ouvre JSON, JSONL, XML et INI en arbre ou en tableau. Une page de tâche enregistre ses réglages sous un nom, l'**Historique** rouvre une exécution passée et annule celle qui peut l'être, et un lecteur USB se retire en toute sécurité, en nommant le programme qui l'utilise encore.
- **Menu de l'Explorateur** : **File DO..** parle désormais la langue de Windows, ne propose Unsecure que sur les fichiers `.fd-sec` et figure dans le premier menu du clic droit de Windows 11. Un fichier `.fdd` reçoit ses propres entrées : monter, monter en lecture seule, informations, vérifier, compacter, changer le mot de passe, sceller et exporter ; sous Windows 11, elles sont dans *Afficher d'autres options*, et la version Microsoft Store ne les a pas.
- **Disques virtuels, sauvegardes et archives** : un disque virtuel mal fermé est vérifié et réparé au montage. `backup set` réunit des dossiers et des fichiers de plusieurs endroits et les remet en place, aussi pour un autre utilisateur ou sur un autre lecteur ; une sauvegarde restaurée retrouve ses dates exactes et les attributs lecture seule, caché et système ; une sauvegarde nomme ce qu'elle a dû laisser de côté. `archive` crée des 7z protégés par mot de passe avec 7-Zip et copie des entrées d'un zip à l'autre sans décompresser.
- **Nouvelles commandes pour les fichiers et le texte** : `exists`, `touch`, `attrib`, `link`, `split`, `combine`, `prune` et `unblock` ; `holders` nomme les programmes qui gardent un fichier ouvert ; `find-text` cherche dans les fichiers et `write-text` les écrit ; `data` vérifie, lit et modifie des fichiers JSON, JSONL, XML, INI et CSV avec aperçu et annulation ; `tail` et `watch` suivent un journal ou un dossier ; `info` montre la version, la signature et la marque de téléchargement d'un programme et la taille d'une image en pixels.
- **Nouvelles commandes pour l'ordinateur et le réseau** : `query` renseigne aussi sur les ports réseau, les adaptateurs, le DNS, la mémoire, les programmes installés, les services, les tâches planifiées, le journal des événements, le registre, les certificats et les variables d'environnement ; `fetch` vérifie une adresse web ou télécharge un fichier et ne le publie qu'une fois complet ; `probe-port` vérifie si un port répond ; `process stop` arrête exactement le processus nommé ; `task` ajoute ou retire une tâche planifiée, avec annulation ; `eject` libère un lecteur USB ; `checkup` vérifie un nouveau lecteur en une seule exécution.
- **Lancer d'autres programmes** : `run` lance n'importe quelle longue commande, garde son journal complet, l'arrête à une limite de temps ou de silence et peut la laisser en arrière-plan sous un numéro ; `lock` et `run --lock` empêchent deux scripts de travailler sur la même chose en même temps ; `wait` attend aussi un port, une adresse web, un programme ou une simple pause.
- **Des réponses plus claires** : `filedo can` dit si FileDO sait faire quelque chose et `filedo copies` liste les copies de FileDO sur cet ordinateur ; `filedo help reasons` et `filedo help exit-codes` expliquent les mots et les nombres d'une réponse ; l'aide de chaque paramètre dit ce qu'il fait, avec son unité et sa valeur par défaut ; `--quiet` n'affiche que le résultat.
- **Vitesse** : la copie par-dessus des fichiers existants, la copie de nombreux petits fichiers, le déplacement vers un autre lecteur, la suppression et l'annulation de nombreux fichiers, la liste de grands dossiers et la recherche par nom sont plusieurs fois plus rapides ; chaque commande démarre plus tôt ; la fenêtre demande moins de mémoire.
- **Plus prudent avec vos fichiers** : les fichiers aux chemins très longs vont maintenant vraiment à la Corbeille, alors que Windows les supprimait définitivement ; remplacer ou modifier un fichier garde ses droits d'accès, sa date de création et ses attributs ; l'annulation rend les droits d'accès d'origine ; les noms qui finissent par un point ou une espace ne sont plus ignorés ; un déplacement, une restauration, un `secure` ou une annulation interrompus se terminent en relançant la commande ; une copie arrêtée ne laisse rien d'à moitié écrit.
- **Modifié - vérifiez vos scripts** : une lettre de lecteur comme `X:` désigne toujours tout le lecteur (`X:.` est son dossier courant) ; dans un motif, `[` et `]` sont des caractères ordinaires et la casse ne compte pas ; une option mal tapée d'une commande de copie est refusée au lieu de devenir un dossier ; un fichier, un dossier ou un lecteur absent est signalé sur la sortie d'erreur, à part des résultats ; une sortie envoyée vers un fichier ou un tube n'a pas de lignes de progression.

**v2612161400** (Précédente)
- **Nouvelle fenêtre**: le programme à fenêtre, toujours `filedo_win.exe`, est réécrit en WPF, et une mise à jour conserve vos réglages, votre historique et les associations de fichiers. Il embarque son propre runtime .NET 10 : il n'y a rien d'autre à installer et les téléchargements sont sensiblement plus lourds. Tirez le bord de la liste des sections pour régler sa largeur ; la fenêtre la retient.
- **Nouvelles pages de la fenêtre**: **Fichiers, tailles et sommes de contrôle** liste les fichiers par nom, âge et taille, additionne la taille des dossiers et calcule ou vérifie les sommes de contrôle ; **Vérifier une sauvegarde** lit entièrement une sauvegarde enregistrée, zip ou scellée, sans la décompresser ni la modifier.
- **Nettoyage, copie et état du disque dans la fenêtre**: **Fichiers en double** montre, avant que vous appuyiez sur **Appliquer le nettoyage**, les fichiers qui seront gardés et ceux qui partiront, et ignore un fichier modifié entre-temps ; **Copier des fichiers** peut reprendre les grands transferts interrompus ; les pages proposent, là où cela a un sens, les modes d'exécution **Vitesse maximale**, **En arrière-plan** et **Écriture vérifiée** ; **Infos sur la cible** affiche les compteurs d'état du disque tels que Windows les rapporte.
- **Liste des commandes dans la fenêtre**: les pages **Commande** et **À propos des opérations** couvrent désormais les nouvelles commandes et leurs options, et **À propos des opérations** les filtre selon ce sur quoi elles travaillent et selon qu'elles sont en lecture seule, annulables ou définitives.
- **Gestionnaire de disques**: la vérification d'un disque dit désormais ce qui a été contrôlé et quoi faire ensuite ; un disque mal fermé reçoit un bouton **Réparer** ; un disque monté automatiquement est alors monté en lecture seule et n'est jamais réparé sans votre clic ; et un disque sur partition rebranché est reconnu tout seul.
- **Codes de sortie modifiés - vérifiez vos scripts**: toutes les commandes console, `fdsec`, `vd` et les commandes de fenêtre utilisent désormais une seule table : `0`, `1`, `2`, `10-16`, `20-24`. Une cible absente donne `11`, une erreur d'usage ou une confirmation refusée `10`, une cible dangereuse qui exige une personne en `--json` `12`, une commande de conteneur arrêtée `16` (la fermeture propre de `reveal` reste `0`). `fdsec` et `vd` abandonnent leurs anciens codes : mauvais mot de passe `20`, endommagé `21`, non pris en charge `22`, pas de transport `23`, occupé `24`. Il n'y a ni mode de compatibilité ni période de transition.
- **Une seule réponse et un seul historique**: `--json`, sur n'importe quelle commande, y compris celles de la fenêtre, répond par une ligne contenant `command`, `verdict`, `exitCode`, `status`, `reason` et `message`, ainsi que, le cas échéant, la durée, les fichiers créés et le numéro d'annulation. Une exécution en mode texte se termine par une ligne `Result:`, et `history.json` conserve `command`, `targetKind`, `exitCode`, `verdict`, `reason` et `success`.
- **Corbeille au lieu d'une suppression définitive - vérifiez vos scripts**: `compare .. del`, le nettoyage des doublons, `secure` et `unsecure` avec `del`, `restore .. del` et `rehash` gardent désormais dans la Corbeille Windows ce qu'ils suppriment ou remplacent, avec un numéro d'annulation. FileDO ne compte sur une Corbeille que sur les disques locaux fixes : sur une clé USB, une carte SD ou un partage réseau, ces exécutions s'arrêtent donc avant de rien modifier, sauf avec `--permanent`. L'espace n'est libéré qu'au vidage de la Corbeille, et d'ici là l'original d'un fichier scellé s'y trouve encore : utilisez `secure .. wipe` ou `--permanent` s'il ne doit pas rester.
- **La copie refuse les options inconnues**: `copy` et ses variantes refusent désormais une option inconnue (code `10`) au lieu de l'ignorer - auparavant, `copy --dry-run` copiait les fichiers.
- **Supprimer, déplacer et annuler**: nouveaux `delete`, `move`, `mkdir` et `copy .. replace` ; la copie simple, `restore` et les lots reçoivent eux aussi un numéro d'annulation ; `undo list` montre les exécutions récentes et `undo <numéro>` remet les choses en place sans écraser un fichier plus récent.
- **Examiner les fichiers**: nouveaux `list`, `sizes`, `hash`, `read-text` et `text-info` ; `info` peut ajouter une somme de contrôle (`--hash`) ou un résumé de l'encodage (`--text`) et montre désormais la cible des liens et les compteurs d'état du disque.
- **Modifier du texte**: `replace-text` remplace un texte exact, ou un motif avec `--regex`, et insère, ajoute ou supprime des lignes. Il conserve l'encodage et les fins de ligne, modifie tous les fichiers ou aucun, et refuse quand le nombre de correspondances n'est pas celui que vous attendiez.
- **Attendre**: `wait` se termine dès qu'un fichier apparaît, disparaît, cesse de grossir ou est libéré, qu'une ligne apparaît dans un fichier ou qu'un processus s'arrête ; `--timeout` est obligatoire.
- **Informations sur l'ordinateur**: `query system`, `cpu`, `processes`, `drives`, `devices`, `git` et `vm` renseignent sur Windows, le processeur, les programmes en cours, les disques, les périphériques, l'historique git local d'un fichier et les invités Hyper-V. `vm start` et `vm stop` démarrent un invité ou l'arrêtent, et seulement tant que l'option des Réglages **Permettre à d’autres programmes de demander à FileDO de travailler avec mes fichiers, l’écran, le presse-papiers ou le réseau** est activée - elle est désactivée tant que vous ne l'activez pas.
- **Plusieurs étapes en une commande**: `offload` copie, vérifie le SHA-256 par relecture puis met les sources à la Corbeille ; `mirror` aligne un dossier sur sa source en mettant les fichiers en trop à la Corbeille (`--no-prune` les garde) ; `select` filtre des fichiers puis les archive, les copie, les déplace, les supprime, calcule leurs sommes ou les modifie ; `chain` exécute des étapes et s'arrête au premier échec ; `vd run` monte un disque virtuel, y exécute une commande et le démonte.
- **Archives et sauvegardes**: `archive` regroupe des fichiers, des masques ou des dossiers dans un zip ou un `.fd-sec` vérifié et peut ensuite supprimer ou effacer définitivement les sources ; `archive list`, `archive extract` et `archive add` travaillent dans un zip ; un zip peut se nommer `.apk`, `.apks`, `.aab`, `.jar`, `.msix` ou `.appx` ; sont aussi nouveaux `backup verify`, `backup .. --include-root` et `restore .. into-existing`.
- **Options de sécurité**: `--dry-run` montre une modification sans la faire (`--plan-out` l'enregistre pour `apply`) ; `--max-files`, `--max-bytes` et `--max-duration` bornent une exécution ; `--atomic` annule l'exécution quand un élément échoue ; `from --stop-on-error` arrête un lot à la première ligne en échec ; `--on-conflict keep|replace|newer|rename|fail` décide du sort des fichiers existants ; `--retry-locked 5s` attend la fin d'un verrou bref, et un échec nomme le programme qui tient le fichier ; `--receipt` écrit un fichier de preuve que `receipt verify` contrôle ; `--resume` reprend désormais davantage d'exécutions longues.
- **Vitesse et modes d'exécution**: `--turbo` mobilise davantage la machine, `--background` reste discret, et `--verified` relit sur le disque ce qui a été écrit et le compare ; davantage d'opérations traitent désormais plusieurs fichiers à la fois, en nombre choisi selon le type de disque.
- **Filtres de copie**: `--exclude-dir` et `--exclude-file` écartent des dossiers et des fichiers d'une copie, et la réponse les compte ; `--no-keep-empty-dirs` ignore les dossiers vides.
- **Aide pour une commande**: `filedo help <command>` affiche une fiche avec ses options, les valeurs admises, les précautions, les codes de sortie et des exemples.

**v2612071149**
- **Menu contextuel de l'Explorateur**: un nouveau groupe des Réglages, **Menu contextuel de l'Explorateur Windows**, ajoute une entrée **FileDO..** au menu clic droit des fichiers et des dossiers (sous *Afficher plus d'options* dans Windows 11) ; il reste désactivé tant que vous ne l'activez pas, vous cochez lesquelles des 9 opérations sur les fichiers et des 13 opérations sur les dossiers il propose - les tests, le remplissage et les opérations qui modifient ou suppriment des fichiers sont décochés au départ - et **Appliquer le menu contextuel** l'écrit pour votre propre compte Windows sans droits d'administrateur, ou retire les seules entrées de FileDO et rien d'autre ; une entrée ouvre FileDO dans sa propre fenêtre sur la page de cette opération, le fichier ou le dossier déjà renseigné, pour que vous choisissiez la destination et les options - pour une sauvegarde, où et comment - avant que rien ne s'exécute ; *Infos sur la cible* lit tout de suite, et *Effacer ce fichier définitivement* demande la confirmation WIPE saisie dans une console ; dans la version du Microsoft Store, le groupe explique seulement que le menu de l'Explorateur est fourni avec le paquet
- **Envoi des logs**: **Envoyer les logs à l'auteur** sur la page À propos crée désormais d'abord le zip et le montre dans une fenêtre de vérification avant qu'un programme de messagerie ne s'ouvre - le nom et la taille de l'archive, chaque entrée avec son état (inclus, tronqué, omis ou illisible) et un aperçu du texte déjà expurgé, avec **Ouvrir l'archive** et **Enregistrer une copie..** ; une archive de plus de 20 Mo ne peut pas être envoyée de là, mais peut toujours être ouverte ou enregistrée ; **Envoyer..** joint le zip à un nouveau message si votre programme de messagerie prend en charge Simple MAPI, et sinon place le fichier d'archive lui-même dans le presse-papiers pour le coller dans un message, le sélectionne dans l'Explorateur et n'ouvre un lien de messagerie que si un programme de messagerie est enregistré ; Annuler ou Échap dans la vérification, ou l'abandon du message auquel le zip est joint, supprime aussitôt le zip temporaire
- **À propos et auteur**: la page À propos nomme l'auteur Serhii Zhyhunenko, avec le site `https://sza.od.ua` écrit en toutes lettres sous le nom, et ne porte plus de lien de courriel ni de lien séparé vers les autres outils de l'auteur ; la ligne que `filedo.exe` affiche au démarrage, son aide et le texte d'utilisation de `filedo_check.exe`, `filedo_fill.exe` et `filedo_test.exe` nomment l'auteur et ce site au lieu d'une adresse de courriel et donnent l'adresse du site du produit
- **Noms et aide**: une commande porte un seul nom partout où elle est proposée - *Ouvrir FileDO* de la zone de notification s'appelle désormais **Opérations FileDO**, comme le bouton du Gestionnaire de disques pour la même commande, et l'élément de la zone de notification et le bouton *Ouvrir dans le gestionnaire de disques* de la liste des disques s'appellent **Gestionnaire de disques**, comme la ligne du rail ; l'élément Gestionnaire de disques de la zone de notification amène la fenêtre sur l'écran où se trouve le pointeur ; dans les Réglages, l'option **Permettre à d’autres programmes de demander à FileDO de travailler avec mes fichiers, l’écran, le presse-papiers ou le réseau** a un bouton **?** - le survol ou le focus affiche une courte explication, un clic garde l'explication complète ouverte jusqu'à Échap ou Fermer - et le bouton ne bascule jamais l'option
- **Site et pages d'aide**: le site et les pages d'aide installées avec FileDO utilisent un seul jeu partagé de contrôles de page, toujours sans aucune requête vers un autre serveur et toujours fonctionnels quand une page d'aide est ouverte directement depuis le disque ; le bouton de thème est une seule icône dont l'infobulle nomme le thème vers lequel il bascule ; un bouton de copie qui n'accède pas au presse-papiers sélectionne la commande pour que Ctrl+C la copie ; le guide d'assistance et la page de confidentialité décrivent la nouvelle étape de vérification de *Envoyer les logs*, et le pied de page de l'accueil et de la page de confidentialité cite StreamsPlayer et Filler pour Android et Wear OS

**v2611270100**
- **Nouveau hachage**: `filedo rehash <path>` réécrit chaque fichier pris en charge sur place : il reçoit un nouveau SHA-256 et une infime variation de taille conforme au format, son contenu et ses métadonnées restent les mêmes et il s'ouvre toujours dans son programme habituel - PNG, JPEG (photos de smartphone avec carte de gain ou photo animée comprises), HEIC et AVIF, WebP, GIF89a, BMP, TIFF et RAW, PDF, ZIP, Office, OpenDocument et EPUB, RTF, fichiers texte et web, JSON, XML et SVG, WAV, FLAC, MP3, AIFF, MP4, MOV et 3GP, MKV et WebM, AVI, MPEG-TS et MPG ; l'original n'est remplacé qu'après vérification du nouveau fichier par un lecteur strict, les fichiers non pris en charge, endommagés, en lecture seule ou signés sont ignorés avec un motif, Windows et Program Files sont refusés, et les mêmes fichiers peuvent être retraités autant de fois que voulu
- **Sauvegarde**: `keep-days <1-999>` garde des sauvegardes datées et supprime celles qui ont plus que ce nombre de jours, d'après la seule date du nom de fichier ; `keep-monthly` garde en plus pour toujours la première sauvegarde de chaque mois ; les anciens fichiers ne sont supprimés qu'après relecture du nouveau, et **Sauvegarder un dossier** propose les deux
- **Guides**: les pages de la fenêtre principale et le Gestionnaire de disques renvoient au guide du site sur ce que vous faites, dans votre langue lorsque le site la propose, en anglais sinon
- **Fenêtre**: une page de tâche conserve la cible et les options saisies quand vous consultez une autre page puis revenez, les champs de mot de passe et de confirmation restant effacés ; un lecteur réseau lent ou déconnecté ne fige plus la fenêtre pendant la liste des lecteurs ; les longs libellés des préréglages du test de vitesse ne sont plus coupés après un changement de page sur les écrans à haute résolution ; le Gestionnaire de disques s'ouvre sur l'écran de la fenêtre qui l'a demandé
- **Apparence et noms**: l'icône du programme, les visuels du Store, le site et les images de partage dessinent désormais le même signe du produit ; la ligne **Gestionnaire de disques** du rail de gauche affiche une icône de disque à la couleur de son groupe, avec une marque indiquant qu'elle ouvre sa propre fenêtre ; la boîte de dialogue de ce qui démarre tout seul s'appelle désormais **Démarrer avec Windows** ; le bouton qui ouvre le rail dans une fenêtre étroite affiche **Menu**
- **Installation et docs**: FileDO s'installe aussi avec Scoop (`scoop bucket add serzhyale https://github.com/SerZhyAle/scoop-bucket`, puis `scoop install serzhyale/filedo`) ; le site gagne une référence des commandes et une courte démonstration de la fenêtre, et le README de chaque langue contient les mêmes tableaux de commandes

**v2611171800**
- **Commandes pour scripts et agents**: `filedo status`, `filedo show`, `filedo quit`, `filedo job list`, `filedo job stop`, `filedo disk-manager show`, `filedo settings show` et `filedo tray start` s'adressent à la fenêtre FileDO déjà ouverte et se terminent par sa réponse sous forme de code de sortie - aucune seconde copie ne s'ouvre ; `filedo commands [--json]` liste toutes les commandes et `filedo version [--json]` donne la version ; `filedo_win.exe open --path <fichier>` ouvre un conteneur `.fdd` ou `.fd-sec` dans sa propre fenêtre, la forme nommée du lancement que fait l'Explorateur ; une commande qui travaillerait avec vos fichiers, l'écran, le presse-papiers ou le réseau est refusée tant que vous n'avez pas activé dans les Réglages **Permettre à d’autres programmes de demander à FileDO de travailler avec mes fichiers, l’écran, le presse-papiers ou le réseau** - c'est désactivé par défaut ; les commandes passent par un canal local que seul votre propre compte Windows peut atteindre, jamais par le réseau
- **Sauvegarde**: le résultat est un seul fichier nommé `<source>-<yyMMddHHmm>`, par exemple `Photos-2611171652.zip`, ou `.fd-sec` s'il est scellé ; `gen 7` garde un jeu numéroté des 7 dernières sauvegardes (`Photos_001.zip` .. `Photos_007.zip`) dans le dossier que nomme `to`, et `stem <nom>` nomme le jeu ; le nouveau fichier est relu avant que le plus ancien ne soit retiré, et une exécution échouée ou arrêtée ne supprime rien ; la page **Sauvegarder un dossier** demande aussi combien de sauvegardes garder
- **Page « Commande »**: **Parcourir les commandes..** liste chaque opération en six groupes avec une description d'une ligne, et **Utiliser cette commande** la sélectionne dans la liste ; la place du résultat a son propre sélecteur de dossier, et la fenêtre retient les dossiers choisis, les 12 dernières commandes lancées (**Récents..** en remet une sur la ligne de commande) ainsi que l'opération, la cible et la destination où la page a été laissée - une exécution tenue hors de l'historique avec `nohist`, une ligne qui porte un mot de passe et toute exécution quand l'historique est désactivé ne sont jamais retenues, les options non plus, et **Oublier les commandes et dossiers récents** vide tout
- **À propos des opérations**: une nouvelle page du rail explique chaque opération - son nom et une description d'une ligne, et un clic sur le nom ouvre le texte complet en mots simples avec une ligne d'exemple ; la zone de recherche en haut (**Ctrl+F**) réduit la liste par nom ou par n'importe quel mot des descriptions
- **Remplissage**: un remplissage avec `del` dit combien de ses fichiers il a supprimés et combien il n'a pas pu l'être, et un fichier laissé en place fait échouer l'exécution au lieu de la laisser se terminer en succès
- **Fenêtre**: le menu *Autres actions* du Gestionnaire de disques affiche une icône sur chaque entrée, et l'archive de diagnostic n'énumère plus de compteurs à zéro pour des données de médiathèque que ce produit n'a pas
- **Docs**: un nouveau guide du site sur les commandes pour scripts et agents, en cinq langues, et `docs/CLI.md`, la liste de ces commandes générée depuis `filedo commands --json` ; la page de confidentialité nomme les réglages de la fenêtre conservés sous votre propre clé utilisateur du registre

**v2611110217**
- **Sauvegarde**: `filedo backup` emballe un dossier, un lecteur ou un dossier réseau dans un seul zip que tout outil zip ouvre - FileDO choisit la densité de compression après un coup d'œil d'au plus 10 secondes aux fichiers, ou `level 0-9` la fixe - et `sec` scelle le zip dans un conteneur `.fd-sec` derrière un mot de passe ; `filedo restore` reconstruit le dossier à côté de la sauvegarde ou là où `to` l'indique, sans jamais fusionner avec un dossier ni le remplacer ; dans la fenêtre, le groupe **Protéger** a les pages *Sauvegarder un dossier* et *Restaurer une sauvegarde*
- **Codes de sortie**: une exécution qui ne peut pas aboutir en donne la raison par son code de sortie : 10 une erreur dans la commande, 11 une cible absente ou pas prête, 12 des droits manquants, 13 trop peu d'espace, 14 une erreur d'E/S, 15 une panne réseau, 16 arrêtée par vous ; 0, 1 et 2 gardent leur sens
- **Raisons**: quand une exécution ne peut pas aboutir, la carte de résultat en donne la raison dans la langue de la fenêtre - un lecteur plein, un fichier qu'un autre programme a ouvert - au lieu d'un simple code de sortie, et le Gestionnaire de disques fait de même ; une copie à court de place dit que le lecteur est plein ; un fichier tenu ouvert par un autre programme est nommé avec ce programme, et il suffit de relancer une fois le fichier libéré
- **Remplissage**: la page Remplir supprime ses fichiers de test après l'exécution tant que la case reste cochée, et la fenêtre propose au démarrage de supprimer les fichiers de test laissés par une exécution précédente
- **Fenêtre**: le bouton **?** ouvre sa page d'aide en haut ; un second lancement de FileDO ramène la fenêtre ouverte au premier plan ; les cases à cocher sont dessinées dans les couleurs du thème et leurs longues légendes passent à la ligne ; les icônes du rail de gauche prennent la couleur de leur groupe
- **Disques**: un disque dont l'entrée de partage nomme un détenteur ou un état que cette version ne sait pas lire n'est pas monté ; un montage fait à l'ouverture de session est journalisé comme fait sous son réglage
- **Site et confidentialité**: la page de confidentialité nomme le partage de disques et le mot de passe enregistré du montage automatique ; la page d'accueil a ses propres adresses en russe et en ukrainien, affiche directement la taille et le SHA-256 du programme d'installation et sépare les vérifications qui ne font que lire des opérations qui écrivent ; les pages de l'aide intégrée ne sont pas indexées par les moteurs de recherche

**v2610211540**
- **Aide**: **F1** ou le nouveau bouton **?** ouvre dans le navigateur la page d'aide de la fenêtre où vous êtes - les pages de tâches, la page des commandes, les paramètres, la page À propos, l'historique et le Gestionnaire de disques - en anglais, russe, ukrainien, allemand et français, avec des repères numérotés sur une image de la fenêtre ; le menu de l'icône de la zone de notification a une entrée *Aide*, et le premier lien de la page À propos ouvre l'index de l'aide
- **Aspect**: tous les boutons ont la même hauteur et des coins arrondis, et une longue légende passe à la ligne au lieu d'être coupée par des points de suspension ; les réponses des boîtes de dialogue ont un aspect neutre unique, Annuler en premier et la réponse qui agit en dernier ; les groupes des paramètres s'ouvrent et se ferment depuis un en-tête avec un triangle d'état
- **Clavier**: **F6** et **Maj+F6** déplacent le focus vers la zone suivante ou précédente de la fenêtre, dans la fenêtre principale et dans le Gestionnaire de disques ; le menu d'aide du Gestionnaire de disques (touches, visite guidée, liens) s'ouvre aussi au clavier - touche **Menu** ou **Maj+F10** sur le bouton **?** - et figure dans son menu *Autres actions*
- **Fenêtres**: une fenêtre ouverte depuis le Gestionnaire de disques ou la zone de notification apparaît maintenant sur l'écran où vous travaillez
- **Fichiers secrets (`.fd-sec`)**: un conteneur créé par un autre programme, dont le nom scellé contient `"`, `<`, `>` ou `|`, n'est plus jugé endommagé - il est vérifié et lu ; la restauration ici s'arrête avant d'écrire quoi que ce soit et indique que ce nom ne peut pas être créé sur ce PC ; `to <chemin>` ou `rename` restaure le fichier sous un autre nom ; un nom scellé qui n'est pas de l'UTF-8 valide est endommagé dans toutes les suites ; les scripts reçoivent la raison fermée `destination-name`
- **Icônes**: les boutons *Réessayer* ont leur propre icône de nouvel essai, et la relecture de la première prise en main dans le Gestionnaire de disques s'appelle *Visite guidée* et a sa propre icône
- **Corrections**: un événement de tâche avec une valeur vide parmi ses nombres ne fait plus lever d'erreur à la fenêtre
- **Documentation**: nouveaux guides du site sur l'effacement des données et sur la version du Microsoft Store, en cinq langues ; les pieds de page et le sélecteur de thème des pages du site sont harmonisés ; les spécifications du format et du comportement des conteneurs `.fdd` passent en version 1.0

**v2610102316**
- **Disques virtuels**: `mount noscan` est retiré - FileDO ne modifie plus les paramètres de Microsoft Defender ; le mot est toujours accepté et ignoré, la fenêtre de montage n'a plus de case antivirus, et le fichier conteneur peut être exclu à la main dans Sécurité Windows
- **Logiciels de sécurité**: les étapes de disque n'exécutent plus PowerShell en commande encodée ni avec un contournement de la stratégie d'exécution - deux signes que les logiciels de sécurité retiennent contre un programme

**v2610091940**
- **Disques**: les actions créer, compacter et monter automatiquement du groupe **Disques**, ainsi que « Image vers fichier », ont maintenant leurs propres icônes du jeu commun au lieu de symboles de remplacement - dans le groupe et dans le Gestionnaire de disques
- **Partage**: un état de disque que le programme de partage nomme par un mot inconnu de cette version s'affiche comme inconnu au lieu de faire échouer toute la réponse; un état inconnu n'est jamais considéré comme fermé et n'autorise jamais un montage
- **Description**: le README, le site et la fiche du Store s'ouvrent maintenant sur « Know your storage before you trust it »; l'effacement est décrit comme une façon de rendre la récupération plus difficile, sans garantie sur les SSD ni sur les disques à copie sur écriture

**v2610070412**
- **Disques virtuels (`.fdd`)**: un volume entier dans un fichier, monté comme lettre de lecteur - `filedo vd new`, `mount`, `unmount`, plus `info`, `verify` et `export` (image brute ou VHD) sans montage, et `grow`, `compact`, `format`, `seal`, `clone`, `pass`, `destroy`; camouflé sans mot de passe, chiffré avec, et jamais l'un appelé l'autre
- **Disques sur partition**: un disque virtuel peut vivre dans une nouvelle partition GPT prise sur l'espace libre d'un disque au lieu d'un fichier - `filedo vd disks` liste chaque disque, son espace libre et pourquoi une zone est utilisable ou non; `vd new part`, `vd image` (copie dans un `.fdd` ordinaire) et `vd adopt`; rien en dehors de l'espace libre n'est touché, Windows demande l'accord d'un administrateur à chaque lecture, et la version du Microsoft Store ne les propose pas
- **Vérification et sécurité**: `chkdsk` vérifie le volume d'un conteneur non monté sans rien écrire, `chkdsk fix` répare un conteneur qui n'a pas été fermé proprement; `vd guard on` enregistre les disques `ram` et démonte proprement chaque conteneur à la fin de votre session; `vd auto` monte un conteneur camouflé à l'ouverture de votre session
- **Partage**: en option, `vd share` propose un disque aux téléphones et tablettes associés à Fast Media Sorter for Windows comme un dossier de plus (`vd open`, `vd close`, `vd autostart`, ou *Partager via Fast Media Sorter & Sharing..* dans le Gestionnaire de disques); ce programme sert les fichiers en SFTP, FileDO n'ouvre lui-même aucune connexion réseau, et un disque chiffré est déverrouillé sur ce PC, jamais depuis le téléphone
- **Explorateur**: la nouvelle fonctionnalité *Disk container files (.fdd)* du setup (`DiskContainerIntegration`) donne à `.fdd` une icône, un double-clic qui monte et *Mount read-only* / *Unmount*; sans programme d'installation, `filedo vd register` fait de même
- **GUI**: un nouveau groupe **Disques** - une page par opération - et le **Gestionnaire de disques**, une seconde fenêtre avec une ligne par disque virtuel, son état en toutes lettres, et monter, démonter, ouvrir et enregistrer depuis la ligne; un montage survit à la fenêtre, et le programme d'installation ajoute l'entrée *FileDO Disk Manager* au menu Démarrer, qui l'ouvre directement
- **Limites**: Windows uniquement; monter demande l'accord d'un administrateur; la version du Microsoft Store lit, vérifie et exporte les conteneurs mais ne peut ni les monter, ni utiliser les disques sur partition, ni les partager
- **Documentation**: nouveaux guides - disques virtuels et partage de disques via Fast Media Sorter; pages du site en allemand et en français, et une page des nouveautés

**v2609260512**
- **Fichiers secrets (`.fd-sec`)** : un conteneur que Windows ne laisse pas FileDO lire est signalé comme illisible, et non comme endommagé
- **Doublons** : les fichiers dont le hachage ne peut pas être calculé figurent dans le rapport au lieu d'être omis en silence ; si le fichier de liste ne peut pas être écrit, `del` et `move` s'arrêtent avant de toucher un fichier
- **Test de capacité** : le rapport nomme les fichiers de test qu'il conserve

**v2609241700**
- **Installateur** : le setup EXE - un bundle WiX contenant le MSI - est publié à côté du MSI nu et du zip
- **Fichiers secrets (`.fd-sec`)** : un fichier est placé dans un conteneur protégé par mot de passe puis restauré - `secure`, `unsecure`, `reveal` - en ligne de commande, depuis le menu de l'Explorateur ou les pages Protect de la fenêtre ; le vrai nom, la taille et les dates de l'original sont scellés à l'intérieur
- **Intégration à l'Explorateur** : le setup ajoute le groupe `File DO..` au menu contextuel (Secure, Unsecure, Wipe this file, Check this file, Info) et le type de document `.fd-sec` ; `filedo fdsec register` / `unregister` fait de même sans installateur
- **GUI** : une nouvelle fenêtre - la liste des tâches à gauche, une page par tâche avec toutes les options de la CLI, plus les pages Command, History, Settings et About ; l'ancienne fenêtre de construction de commandes est retirée
- **Copie** : elle commence dès le premier fichier ; `--precount` compte d'abord l'arborescence pour des totaux et une durée restante exacts
- **CLI** : des codes de sortie uniques - 0 réussi ou terminé, 1 défaut trouvé, 2 vérification impossible ; les identifiants sont masqués avant toute écriture dans l'historique
- **Distribution** : FileDO est sur le Microsoft Store ; `THIRD-PARTY-NOTICES.txt` est inclus dans le zip, le MSI et le paquet Store
- **Documentation** : nouveaux guides - fichiers secrets et "Windows warned you about FileDO"

**v2607301014**
- **GUI** : interface en 5 langues (anglais, russe, ukrainien, allemand, français) avec changement de langue à la volée et icône d'application
- **GUI** : fenêtre "À propos" avec envoi des journaux à l'auteur
- **Confidentialité** : page de confidentialité publiée, liée depuis le site et la fiche du Store
- **CLI** : nouveau slogan "pleasantly paranoid" et texte d'aide plus clair
- **Documentation** : site repensé avec de nouveaux guides pas à pas (vérification du stockage, fichiers et copies, constructeur de commandes GUI)
- **Projet** : sources réorganisées sous `cmd/` (filedo, filedo-check, filedo-fill, filedo-test) ; flux de build et de release séparés

**v2606120121**
- **Wipe** : contrôles de sécurité renforcés pour l'effacement
- **Doublons** : correction de l'exactitude et du parallélisme du cache de doublons
- **Copie** : parcours de répertoires allégés lors de la copie

**v2605152056**
- **Publication** : le build de v2605152052, publié à nouveau ; aucun changement

**v2605152052**
- **Icône** : l'icône de l'application est intégrée dans tous les EXE et dans l'entrée du MSI parmi les programmes installés

**v2605152042**
- **Installateur** : le premier MSI - FileDO s'installe comme un programme Windows, avec le zip à côté

**v2604272228**
- **Distribution** : première publication sur winget (SerZhyAle.FileDO)
- **Binaires** : informations de version PE et manifeste d'application Windows intégrés dans tous les binaires

**v2604271301**
- **Distribution** : la première publication sur GitHub - un zip construit par le pipeline de release GitHub Actions
- **Documentation** : pages GitHub Pages repensées et simplifiées

Avant les publications sur GitHub :

**v2507112115**
- **Refactorisation majeure** : Logique de test de capacité extraite dans un package `capacitytest` dédié
- **Interruption améliorée** : Ajout d'annulation contextuelle avec `InterruptHandler` thread-safe
- **Performance améliorée** : Algorithmes de gestion des buffers et de vérification optimisés
- **Meilleure architecture** : Design modulaire avec séparation claire des responsabilités
- **GUI VB.NET** : Application Windows Forms mise à jour avec meilleure intégration

**v2507082120**
- Ajout de détection et gestion des doublons de fichiers
- Multiples modes de sélection de doublons (old/new/abc/xyz)
- Mise en cache des hachages pour scan de doublons plus rapide
- Support de sauvegarde/chargement des listes de doublons
- Application GUI avec fonctionnalités de gestion des doublons

**v2507062220** (Ancienne)
- Système de vérification amélioré avec vérification multi-position
- Motifs de texte lisibles pour détection de corruption
- Affichage de progrès amélioré et mécanismes de protection
- Corrections de bugs et améliorations de gestion d'erreurs

---

<div align="center">

**FileDO v2612300330** - Outil Avancé pour Fichiers et Stockage

Créé par **sza@ukr.net** | [Licence MIT](LICENSE) | [Dépôt GitHub](https://github.com/SerZhyAle/FileDO) | [Universal Agent Kit](https://serzhyale.github.io/universal-agent-kit/)

---

### Dernières Améliorations

- **Architecture Modulaire** : Refactorisée en packages spécialisés (`capacitytest`, `fileduplicates`)
- **Interruption Améliorée** : Annulation contextuelle avec nettoyage gracieux
- **Opérations Thread-Safe** : `InterruptHandler` amélioré avec protection par mutex
- **Meilleure Performance** : Algorithmes optimisés de gestion des buffers et de vérification
- **GUI Mis à Jour** : Application Windows Forms VB.NET avec intégration améliorée

</div>
