# Extractor Tractor

Splits a song into separate tracks for vocals, drums, bass, guitar, piano and
everything else, so that you can mute your own part and play along.

![The player: play button and position, the chords passing by with a line at every beat, guitar diagrams for each chord, and controls for speed, key and tuning](docs/screenshots/player.webp)

![Six tracks with their waveforms, each with mute, solo and volume. The guitar is muted, and the chorus is marked as a loop](docs/screenshots/tracks.webp)

- **Web application** with accounts and a practice player: mute, solo and volume
  for each track, 50 to 150% speed without changing pitch, key changes, named
  sections to loop on beats or whole bars, a speed trainer, a metronome that follows the band,
  and export of your own backing track.
- **Hands-free**: a foot pedal plays, loops and changes songs while your hands stay
  on your instrument.
- **Key and chords**, found in the recording and shown while the song plays, also
  for a guitar with a capo or a trumpet, with diagrams for guitar, ukulele and piano.
  You can correct them by hand.
- **Chord chart:** the song bar by bar, to read along or to print.
- **Stage mode:** large chords and what comes next, for a phone or tablet on a music
  stand.
- **Tuning:** says how far the recording is from concert pitch, and corrects it with
  one click, so that you don't have to retune your instrument.
- **Two guitars apart**: many recordings have one guitar in the middle and another at
  the sides, which can then be muted one by one.
- **Suggested sections**: the likely verses and choruses, ready to loop.
- **Setlists**, search and several uploads at once, for more than a few songs.
- **Recording yourself** along with the band, to hear how it fits.
- **Sharing**: a private link that lets your bandmates open a song in the player
  and download its tracks.
- **Command line** for your own files.
- **One engine for both**, on the same machine or on another one with a GPU.
- **Practice coach** (optional): a chat beside the player that uses Claude or any
  model behind an OpenAI-compatible API, such as Ollama.

The separation is done by [Demucs](https://github.com/adefossez/demucs), an AI
model that runs on your own hardware. So does [Beat This!](https://github.com/CPJKU/beat_this),
which finds the bars. Recordings are never sent to anyone else,
with one exception that is off by default and that each user has to start: sending a
guitar track to [Music.AI](#lead-and-rhythm-with-musicai).

Most features below come with a picture. The songs in the pictures were written for them
and played by a synthesizer. Tracks, chords, keys and bars are what the program found in
them.

## Command line

You need [ffmpeg](https://ffmpeg.org/download.html), Python 3.11 to 3.14, and
the program for your system from the
[releases page](https://github.com/pcmerc/extractor-tractor/releases). Then
install the engine once:

```bash
extractor-tractor setup
```

This looks for a GPU and downloads the PyTorch that fits, which is about 300 MB
without a GPU and several GB with one. See [Graphics cards](#graphics-cards).

```bash
extractor-tractor separate "My Song.mp3"
```

The tracks are written to the folder `My Song - stems`. Then make a backing
track without the guitar, a bit slower and two semitones lower:

```bash
extractor-tractor mix -mute guitar -speed 0.8 -key -2 "My Song - stems"
```

If the guitar track can be [split further](#two-guitars-apart), its parts are in the
folder `guitar parts`. `mix` knows them too: `-mute guitar-middle` leaves the
guitar at the sides. Songs that you separated with an older version get what newer
ones find out with `extractor-tractor update "My Song - stems"`; the tracks stay as
they are.

`-model` chooses what to split into:

| Model | Tracks | |
| --- | --- | --- |
| `6stem` | vocals, drums, bass, guitar, piano, other | The default. Piano can sound rough. |
| `4stem` | vocals, drums, bass, other | Cleaner, but guitar and keys stay together. |
| `4stem-hq` | vocals, drums, bass, other | Best quality, about four times slower. |

`setup` downloads the default model and the one that finds bars, together 130 MB;
`setup -models all` gets the others too. If you installed the engine before version 0.10,
run `setup` once more, or songs come without bars.
Without a GPU, on four processor cores, the default takes a bit less time than
the song lasts. If something doesn't work, `extractor-tractor doctor` says what is missing.
macOS blocks downloaded programs that aren't signed; allow this one with
`xattr -d com.apple.quarantine extractor-tractor`. Macs with an Intel processor
can't run the engine, because PyTorch dropped them, but can use a remote one.

### Without installing anything but Docker

```bash
docker run --rm --network none --user "$(id -u):$(id -g)" -v "$PWD:/music" ghcr.io/pcmerc/extractor-tractor-engine separate -o /music "/music/My Song.mp3"
```

## Graphics cards

A GPU separates songs much faster than the processor. `setup` installs for
the one it finds; `-gpu` chooses another, or `none`. Afterwards it tries the GPU
and says what songs will be separated on. So does `extractor-tractor doctor`.

| GPU | Systems | What it needs |
| --- | --- | --- |
| NVIDIA | Linux, Windows | NVIDIA's driver |
| AMD | Linux on x86-64 | Radeon RX 6800 to 6950, RX 7000 or RX 9000, the graphics of many Ryzen laptop processors (Radeon 780M, 890M, 8060S and similar), or Instinct. The driver is part of Linux. |
| Intel | Linux on x86-64, Windows | Arc, or the GPU in a Core Ultra, with Intel's driver. On Ubuntu that is `libze1` and `libze-intel-gpu1`. |
| Apple | macOS 14 or newer | Apple silicon |

- **Permission on Linux:** AMD and Intel GPUs can be used by members of a group,
  usually `render`: `sudo usermod -aG render "$USER"`, then sign in again.
- **GPUs in Intel processors** aren't chosen automatically, because older ones
  are too slow or not supported. For a Core Ultra, use `setup -gpu intel`.
- **Other Radeon RX 6000 cards**, such as the 6600 and 6700, aren't supported by
  PyTorch. They often work when they pose as an RX 6800: set the environment
  variable `HSA_OVERRIDE_GFX_VERSION` to `10.3.0`, for `setup` and from then on.
- **AMD on Windows:** PyTorch has no build for it. Songs are separated on the
  processor there.
- **The first song** on an AMD or Intel GPU takes longer, because the driver
  compiles code for the chip. The result is kept in the engine's folder.
- **When the GPU fails**, for example because a song needs more memory than it
  has, the song is separated on the processor instead. `-device` with `cuda`
  (NVIDIA and AMD), `xpu` (Intel) or `mps` (Apple) insists on the GPU.

AMD and Intel support is new and has been tested without such a GPU only. Please
report how it goes with yours.

The engine's Docker image has a variant for each: add `:latest-cuda`,
`:latest-rocm` for AMD or `:latest-xpu` for Intel to its name. `docker run` then
needs `--gpus all` for NVIDIA,
`--device /dev/dri --group-add "$(stat -c %g /dev/dri/renderD128)"` for Intel,
and for AMD the same plus `--device /dev/kfd`.

## Local or remote engine

`separate` and `serve` both take `-backend`. The default, `local`, runs the
model on the same machine. An address sends the songs to another machine that
runs `extractor-tractor engine`.

On the machine with the GPU:

```bash
extractor-tractor engine -addr 0.0.0.0:9443 -token-file engine-token -tls-cert cert.pem -tls-key key.pem
```

The token file is created at the first start. Copy it to the other machine, and
there:

```bash
extractor-tractor separate -backend https://gpu-box:9443 -backend-token-file engine-token "My Song.mp3"
```

If the certificate comes from your own authority, the client has to know that
authority: set `SSL_CERT_FILE` to its certificate on Linux, or add it to the
system's certificates on macOS and Windows. Plain `http` is refused beyond the
same machine unless you pass `-backend-insecure`, which is meant for private
networks and VPNs.

For a website on a server and the engine on a PC at home, there is a
[ready-made setup](#the-website-on-a-server-the-engine-on-your-pc).

## Web application

### On your own machine

```bash
extractor-tractor user add YOUR-NAME
```

```bash
extractor-tractor serve
```

Then open <http://localhost:8080>. It works on phones and tablets too:

<p>
<img src="docs/screenshots/phone.webp" width="260" alt="The player on a phone: position, chords, speed and key">
<img src="docs/screenshots/phone-tracks.webp" width="260" alt="The tracks on a phone, each with mute, solo and volume, and the buttons to save the mix and the tracks">
<img src="docs/screenshots/stage-phone.webp" width="260" alt="Stage mode on a phone: the chord with its diagram, the next chord, and the bars around it">
</p>

### Practising

![The practice tools: the chorus loops at 70% speed, with the speed trainer and the metronome on. Below are saved and suggested sections](docs/screenshots/trainer.webp)

- **Loops:** drag across the tracks to loop a part. It starts and ends on a beat, so
  that it repeats in time; choose *On a bar* for whole [bars](#bars-and-chord-chart), or
  *Anywhere*. Drag an end to change it, or use the buttons to move the loop or make it
  shorter or longer by as many beats or bars as you choose.
- **Sections:** save a loop under a name. A click on the name takes you back to it. The
  program also [suggests sections](#suggested-sections).
- **Speed trainer:** plays the loop slowly and speeds it up by itself, for
  example from 70 to 100%, 5% faster after every second time.
- **Metronome:** clicks on the beats that were found in the recording, so it
  stays with a band that speeds up or slows down. If it clicks between the beats
  or at another tempo than you would, tap along with the song: press T on every
  beat, a few times.
- **Stage mode** fills the screen with the chord that is played, the next one and when
  it comes, the bars around it, and the section that follows. It works with a foot pedal,
  and the next song of a setlist opens in it as well. Press F or Escape to leave.

  ![Stage mode on a tablet: a large C chord with its diagram, G in 7 beats, the beats of bar 12, eight bars around it, and that the chorus comes in 1 bar](docs/screenshots/stage.webp)

- **Foot pedal:** see [below](#hands-free).
- **On all your devices:** sections, volumes, speed and the other settings of
  your own songs are stored with the song on the server. For songs that someone
  shared with you, they stay in your browser until you sign out.

### Hands-free

Page turners and other pedals that connect by Bluetooth or USB as a keyboard work in the
player. Choose *Foot pedal…*, then what you want to do, and press the pedal: play or pause,
go back to the start, mark a loop, go to the next section, change the speed, record, say
where beat 1 is, turn stage mode on, or open the next song of a setlist. To mark a loop with one pedal, press it where the loop
starts, where it ends, and once more to turn it off. The choice is kept on each device.
Pedals that only send MIDI don't work.

<img src="docs/screenshots/pedal.webp" width="380" alt="The foot pedal settings: a list of actions, four of which have a key">

While you play, and for five minutes after, the screen stays on. Browsers allow that only
over https or on the same machine, and may refuse it when the battery is low.

### Songs from older versions

New versions find out more about a song. Songs that are here already get that too,
without being uploaded again: choose *Update* on the song's page, or *Update all* in
your list. It takes less time than separating a song, and you can go on playing
meanwhile. The tracks, your sections, corrected chords, settings, setlists and links
stay. Songs from before version 0.10 get [bars](#bars-and-chord-chart), those from before
0.8 also the tuning, those from before 0.7 also the
[guitar in two parts](#two-guitars-apart), and older ones the chords, suggested
sections and beats for the metronome.

### Your songs

![The list of songs with length, tempo and key. One is being separated, another is next. Above are the upload field, setlists and search](docs/screenshots/library.webp)

- **Several at once:** choose or drop as many files as you like. They are sent one
  by one, each as soon as there is room in the queue: by default, two songs per
  user can wait or be separated at a time (`serve -max-active`). You can go to
  other pages of the application meanwhile, but closing or reloading it ends the
  uploads that are left.
- **Finding a song:** with more than five songs, you can search by title or key and
  change the order. *Edit* changes the title.
- **Setlists** put songs in the order you play them. Each song's page then leads to
  the one before and after it. A song can be in several setlists, and deleting a
  setlist keeps its songs.

  ![A setlist with four songs in order, and how long they take in all](docs/screenshots/setlist.webp)

- **Keeping songs:** songs are deleted after a week, together with their sections,
  settings and corrected chords, and disappear from setlists. *Keep* in the list or
  on the song's page ends that for a song, for up to 10 songs. *Keep them all* does
  it for a setlist. *Stop keeping* gives a song a week again.

### Recording yourself

*Record* plays the song and records your microphone or audio interface at the
same time. It counts you in, starts at the current position, and stops at the end
of the loop if one is on, or when you press *Stop*. Then press play to hear your
take together with the band. It has a track of its own with mute, solo and volume,
goes along when you change speed or key, and is part of *Save this mix*.

![A take of the second chorus on its own track below the band, whose guitar is muted](docs/screenshots/record.webp)

- **Use headphones,** or the microphone picks up the band as well.
- **Timing:** sound takes a moment to reach your ears and to come back from the
  microphone, and browsers often don't know how long. If your takes sound late, use
  *Measure the delay*: hold your headphones against the microphone while a few
  short sounds play. With an instrument plugged in directly that isn't possible;
  move the slider below your take until it fits. Both are remembered.
- **Your takes stay in this browser.** They are never sent to the server and are
  gone when you delete them or sign out, or when the song is deleted. Takes for
  songs that someone shared with you also go after a month without use. *Save as a
  file* keeps one for good.

The browser asks before a page may use the microphone, and allows it only over
https or on your own machine. This was tested with Chromium and Firefox, with a
simulated microphone.

### Key and chords

The chords pass by above the tracks, with a line at every beat, and follow the
key change. Click one to go there. On the command line, `separate` writes them
to `chords.txt`, next to the tracks, and keeps one that is there already unless
you use `-force`.

**Chords for your instrument:** *Show the chords for* writes them as shapes for a
guitar with a capo, and marks the fret that makes them easiest, or for instruments
in B♭, E♭ and F, such as trumpet, alto saxophone and French horn. This changes only
what is written, not the sound. On the command line, `separate -chords-for capo2`
does the same for `chords.txt`; `bb`, `eb` and `f` are the others.

**Chord diagrams** show how to play each chord on guitar, ukulele or piano, for the
instrument and key that you chose above. Click one to see another way to play it. They
are common fingerings, not necessarily those of the recording.

![A song in B flat, written for a guitar with a capo on fret 3: the chords are G, D, E minor and C, with diagrams](docs/screenshots/capo.webp)

**To correct them,** choose *Correct them* above the chords of your own song and
click a chord. You can rename it, alone or together with all others of that name,
move its start by a beat, split it, or give its time to the chord before it. The
key can be changed there too. Everything is saved at once and also shows for people
who open the song through a link. *Back to the estimates* removes all corrections.

![Correcting a chord: buttons to rename it, move it by a beat, split it or remove it, and to change the key](docs/screenshots/correct.webp)

They are estimates, so check them by ear. By itself, the program finds only major,
minor and seventh chords, and gives anything else the nearest of those names. With
180 recordings of a single guitar whose chords are known, the root and major or
minor were right 77% of the time, and the key in 131 of them. The same recordings
helped to tune the program, so expect a bit less. Songs with nothing but drums or
voices get no chords.

### Bars and chord chart

*Chord chart* shows the song bar by bar, with sections as headings. It marks the bar that
is played; click one to go there. *Print…* puts it on paper, or into a PDF, together with
the chord diagrams if they are on. On the command line, `chords.txt` has the same chart
below the list of chords.

![The chord chart of a waltz: four bars per line, headings for intro, verse and chorus, and the current bar highlighted](docs/screenshots/chart.webp)

<p><img src="docs/screenshots/sheet.webp" width="460" alt="The same chart as a printed page, with diagrams for its four chords"></p>

The program estimates where bars begin. If it is wrong, one tap puts it right:

- *Beat 1* (or the key B) says that a bar begins at the current position. All others
  follow, forwards and backwards.
- *Beat 1 from here on* (Shift and B) leaves what comes before as it is. Use it where a
  song has an odd bar.
- If bars are twice too long or too short, choose the number of beats beside it.

Check the bars by ear before you rely on them. In a test, the program listened to a minute
of 113 songs from [Slakh2100](http://www.slakh.com), whose bars are known:

| Songs | Right | Lines right, but twice or half as many | Wrong, at least in part |
| --- | --- | --- | --- |
| 93 with the same bars throughout | 65 | 11 | 17 |
| 20 with odd bars | 3 | | 17 |

After an odd bar, the estimate often stays off, so expect to use *Beat 1 from here on*
there. The test songs were played by software from sheet music, not by a band, so real
recordings may do better or worse. Half of the songs also helped to choose the
settings; the other half did a little worse.

### Tuning

Old recordings, live ones and those that were sped up are often a bit higher or lower
than an instrument that is tuned to A = 440 Hz. The player says by how much, in cents:
100 are a semitone. *Correct it* brings the song to concert pitch. You can also enter
any number up to 50, for example to match a piano that you can't tune. This is part of
*Save this mix* too. On the command line, `separate` says which `mix -key` corrects it.

In a test with 14 recordings that were shifted on purpose, the shift was found to
within 2 cents, which nobody can hear. Songs where the instruments don't agree, or
with little but drums and voices, show no tuning. A recording that is about half a
semitone off could be meant either way, so check that the key is what you expect.

### Two guitars apart

With the model `6stem`, the guitar track is split once more, by where it sounds: in
the middle, or at the sides. Under *Guitar* in the player you choose between the whole
track and these two, which add up to the whole track.

![The guitar in two parts: a solo in the middle, and the rhythm at the sides, which is muted](docs/screenshots/guitars.webp)

This separates places, not players. Often the lead is in the middle and the rhythm at
the sides, but not always. In a test with 43 rock songs that have a guitar:

- 28 could be split. In about a third of those, the two parts clearly play different
  things. In the others they are mostly one guitar that was recorded twice or has an
  effect.
- 15 could not, because the whole guitar sounds from the same place. The player says so.

#### Lead and rhythm with Music.AI

[Music.AI](https://music.ai/) is a paid service that isn't part of this program. Its
module *Guitar Parts* is made for telling lead from rhythm guitar, wherever they sound.
It is off unless the operator starts the web application with `serve -music-ai`, or sets
`MUSIC_AI=true` in `.env`. Then every user can use it with an account of their own there:

1. Buy credit at Music.AI. The module cost $0.10 per minute of music in December 2026.
2. Make a workflow there with the module *Guitar Parts*, and name its outputs `lead`
   and `rhythm`.
3. Create an API key there. Then click *Lead and rhythm…* on the song's page.

Only the guitar track of that song is sent, never the whole song or its title. When the
result has arrived, the job at Music.AI is deleted. Whether that also deletes the guitar
track they received isn't documented, and a job whose result never arrives stays there
until you delete it. If something fails on the way back, *Lead and
rhythm…* goes on with the same job, so you don't pay twice.

On the command line, for a folder that `separate` made:

```bash
extractor-tractor guitars -key-file music-ai-key -workflow my-workflow "My Song - stems"
```

Without `-workflow` it lists your workflows and sends nothing.

### Suggested sections

Click a suggestion, such as *Verse 1* or *Chorus 2*, to loop it. *Save this loop*
keeps it with your own sections, where you can rename it, and *Save all* does that
for all of them. `chords.txt` has the sections as headings.

The program looks for places where much changes, and takes for a chorus what comes
back with the same words. Songs without vocals get *Part 1*, *Part 2* and so on, and
very short ones nothing.

These are guesses too. With 22 songs that weren't used to tune the program, and
whose sections experts had marked ([SongFormBench](https://huggingface.co/datasets/ASLP-lab/SongFormBench)),
the name was right 76% of the time, counting a pre-chorus as part of the verse. Of
the places where a section starts, it found 79% within three seconds but only 44%
within half a second, so a loop may begin a beat or a bar off. *Start* and *End* set
it anew at the current position. The program also tends to cut long sections in two.

### On the internet

You need a server with Docker, about 8 GB of memory and 15 GB of disk space (30 GB
with a GPU), and a domain name that points to it.

```bash
cp .env.example .env
```

Set `DOMAIN` in `.env`, then:

```bash
docker compose up -d
```

This starts three containers: a proxy that gets its own https certificate, the
web application, and the engine, which has no internet access. New users need an
invite code; each code works once:

```bash
docker compose exec web extractor-tractor invite
```

The images come from `ghcr.io`, and nobody needs an account to download them. To
build them yourself, run `docker compose build` first.

`.env.example` explains the settings, including those for a GPU. All
limits, such as upload size and songs per day, are options of `serve`; see
`extractor-tractor serve -h`.

**Accounts:** the admin page, or `extractor-tractor user` on the server, which lists,
blocks and deletes accounts and helps people who can't sign in. **Updates:** `docker compose pull`, then
`docker compose up -d`. **Backups:** see [below](#backup-and-restore). **Disk space:** a song takes roughly 30 to 60 MB per minute. Kept
songs stay, so plan for up to `MAX_KEPT` songs per user. Uploads are refused when
less than 5 GB is left.

### The website on a server, the engine on your PC

A small server without a GPU runs the website, and your PC at home separates the songs.
The server needs about 1 GB of memory, and disk space for the songs. While the PC is off,
everything that is ready can still be played. New songs wait until it is back, and one
that was interrupted starts again.

Songs and the engine's token travel between the two, so connect them with a VPN such as
[Tailscale](https://tailscale.com) or [WireGuard](https://www.wireguard.com). Then no
port has to be open at home.

**On the PC**, install Docker and a current driver for the GPU: Docker Desktop with WSL 2
on Windows, or Docker with the NVIDIA Container Toolkit on Linux. Download *Source code*
from the [releases page](https://github.com/pcmerc/extractor-tractor/releases), unpack
it, and open a terminal in that folder. For an NVIDIA GPU:

```bash
docker compose -f compose.engine.yaml -f compose.gpu.yaml up -d
```

This downloads about 4 GB. For AMD or Intel on Linux, use `compose.amd.yaml` or
`compose.intel.yaml` instead, with `RENDER_GROUP` as in `.env.example`; without a second
file, the processor does the work. See whether *separating on* names your GPU:

```bash
docker compose -f compose.engine.yaml -f compose.gpu.yaml exec engine extractor-tractor doctor
```

Save the engine's token in a file, which you need on the server:

```bash
docker compose -f compose.engine.yaml cp engine:/token/engine engine-token
```

Only the PC itself can reach the engine so far. Let Tailscale pass it on to your other
machines, also after a restart:

```bash
tailscale serve --bg --tcp 9443 tcp://localhost:9443
```

With another VPN, set `ENGINE_LISTEN` to the PC's address in it, in a file `.env` in that
folder, and run the first command again. Docker Desktop should start when you sign in, and
the PC shouldn't go to sleep.

**On the server**, start as [above](#on-the-internet), with `DOMAIN` in `.env`. Add these
lines, with the PC's address in the VPN, which `tailscale ip -4` shows there:

```
COMPOSE_FILE=compose.yaml:compose.remote.yaml
ENGINE_URL=http://100.64.0.7:9443
ENGINE_INSECURE=true
```

`ENGINE_INSECURE=true` allows `http`, because the VPN encrypts the connection. Never use
it without one. Copy the token file to the server, put it where only the web application
can read it, and delete the copies:

```bash
sudo install -D -o 65532 -m 400 engine-token secrets/engine-token
```

```bash
docker compose up -d
```

If `docker compose logs web` says that the engine is not ready, the server can't reach the
PC, or the token is wrong.

- **Speed:** the PC sends back 30 to 60 MB per minute of music, so songs also take as long
  as your upload at home needs for that.
- **Updates:** update both, so that they have the same version: on the PC, the first
  command with `pull` instead of `up -d`, and then the first command.
- **Practice coach:** its model can run on the PC too, for example with Ollama. Pass on its
  port in the same way: `tailscale serve --bg --tcp 11434 tcp://localhost:11434`. Then set
  `COACH=openai`, `COACH_URL=http://100.64.0.7:11434/v1`, `COACH_MODEL` and
  `COACH_INSECURE=true`. Ollama asks for no password, so everybody in your VPN can use it.
  Choose a model that fits into the GPU's memory beside the engine: with 16 GB, one of
  about 8 billion parameters, not 70.

This has been tested with both parts on Linux and without a GPU. Please report how it goes
on Windows.

### Backup and restore

This saves all accounts and songs in one file. The site can go on running:

```bash
(umask 077; docker compose exec -T web extractor-tractor backup - > backup.tar)
```

See whether the file is complete:

```bash
docker compose exec -T web extractor-tractor restore -check - < backup.tar
```

**Keep the file private.** It holds everybody's songs and addresses, and the keys that
protect the second step of signing in. Encrypt it before you store it with somebody else,
for example with [age](https://age-encryption.org) or `gpg`. Copy it to another machine:
a backup on the same disk doesn't help when the disk breaks. Your settings aren't in it,
so keep `.env` and the folder `secrets` too, also in private. The engine needs no backup.

To put it back, on this server or on a new one, stop the site first:

```bash
docker compose stop web
```

```bash
docker compose run --rm --no-deps -T web restore -replace - < backup.tar
```

```bash
docker compose up -d
```

The file is checked before anything changes. What was there before is moved to a folder
`before-restore-…` in the volume `extractor-tractor_data`, and not deleted, so there has to
be room for both. After a restore, everything is as it was at the time of the backup: old
passwords count again, and songs, accounts and links that were deleted since are back.
Everybody has to sign in again. Songs that nobody kept and whose time is up by now are
deleted as usual.

Without Docker, it is `extractor-tractor backup FILE` and `extractor-tractor restore FILE`.

### Signing in

Users look after their account under their name at the top of the page.

![The account page with ten recovery codes left, and an authenticator app as a second step](docs/screenshots/account.webp)

- **Recovery codes** are the way back in after a forgotten password, and they need
  nothing from you. Users make ten of them, each works once, and the page reminds
  people who have none.
- **A link by e-mail** needs a mail server. Users add their address, confirm it, and
  can then ask for a link to a new password. They also hear when something about
  their account changes. Set `MAIL_SERVER`, `MAIL_FROM` and `MAIL_PASSWORD_FILE` in
  `.env`, or:

  ```bash
  extractor-tractor serve -mail-server smtp://user@mail.example.com:587 -mail-from "Stems <stems@example.com>" -mail-password-file mail-password
  ```
- **A second step** is up to each user: codes from an authenticator app, passkeys
  (fingerprint, face, PIN or a security key), or both. A new password by code or
  link doesn't skip it. Passkeys belong to the address of your site: after moving to
  another domain, users need their app or a recovery code and make new ones.

Somebody who has lost everything needs you. An admin can make a link to a new password
on the website, `extractor-tractor user password NAME` sets one, and
`extractor-tractor user one-step NAME` turns their second step off. Make sure that it is
really them who asks.

### Sharing songs

*Share* on a song's page creates a link. Whoever opens it gets the same player
and can download the tracks, but can't change or delete anything, and doesn't
see your sections and settings. The link works
until its owner stops sharing or the song is deleted, so for a song that you keep
it works until you end it.

<img src="docs/screenshots/share.webp" width="460" alt="The dialog with the link to a song, a button to copy it and one to stop sharing">

By default only people with an account can open links. `SHARING=anyone` in
`.env` (or `serve -sharing anyone`) drops that condition, and `off` removes the
feature. Links that exist when you turn it off stop working, until you turn it
on again.

### Looking after the site

Make yourself an admin, on the server:

```bash
docker compose exec web extractor-tractor user admin NAME
```

Then *Admin* appears at the top of the page. There you

- deal with reported songs,
- see the accounts, with their number of songs, the space they take and the day of their
  last visit; block or delete them, or make a link to a new password,
- make invites.

![The admin page: a reported song with what to do about it, the accounts, and invites](docs/screenshots/admin.webp)

Everybody who can open a shared song can report it, with a reason. You can then listen to
it and leave it alone, end the link for good, delete the song or block its owner. Owners
are told what happened, but not who reported it. With a mail server, admins hear about new
reports.

Admins can't see which songs people have or listen to them. The only exception is a shared
song that somebody reported, until the report is dealt with. Admins can't change each
other's accounts either: that takes the command line, like `user not-admin NAME`.

### Your responsibility

If strangers can use your site, you are responsible for what they upload. Songs
are private to each user unless they share them, and deleted after a week unless
their user keeps them, which limits the problem but doesn't remove it. `MAX_KEPT=0`
in `.env` turns keeping off. Look at the reports, and consider terms of use and a contact
address for complaints from people who don't have the link to a song.

## Practice coach

Off by default. It answers questions about practising the song on the page. It
receives the questions, the song's title, length, tempo, key, chords, suggested
sections and tracks, and the player's settings, never the recording. The page tells users where the answers
come from.

<img src="docs/screenshots/coach.webp" width="620" alt="The practice coach answers a question about rushing">

This answer comes from Qwen3 4B, a small model that ran on the same computer. Larger ones
know more, and any of them can be wrong.

With Claude:

```bash
extractor-tractor serve -coach anthropic -coach-key-file anthropic-key
```

With a model on your own machine, here through Ollama:

```bash
extractor-tractor serve -coach openai -coach-url http://localhost:11434/v1 -coach-model llama3.3
```

`-coach-model` picks a model, and `-coach-daily` limits the questions per user
and day, which also limits the cost.

## Development

Go, ffmpeg and Node are enough for most of it; the engine is replaced by a fake
in the tests.

```bash
go test ./...
```

```bash
node --test internal/web/jstest/*.test.mjs
```

The Python worker has its own tests, which need its dependencies:

```bash
python -m pytest worker
```

| Folder | |
| --- | --- |
| `cmd/extractor-tractor` | the commands |
| `internal/web` | web application; `static` has the pages, without a build step |
| `internal/engine` | local and remote engine behind one interface |
| `internal/media`, `internal/sandbox` | ffmpeg, and the cage it runs in |
| `internal/catalog` | the models, pinned by hash |
| `internal/coach` | practice coach |
| `internal/musicai` | lead and rhythm guitar from Music.AI |
| `internal/auth`, `internal/mail` | passwords, codes and passkeys; messages to users |
| `internal/backup` | saves the site in one file, and puts it back |
| `internal/music` | names of keys, chords and sections |
| `worker` | the Python part that runs the model |

[SECURITY.md](SECURITY.md) describes what is protected and how.

### Releases

Every push to `main` is tested and, if its commits call for it, released: a
version tag, programs for Linux, macOS and Windows with checksums, and images on
`ghcr.io`. The first word of each commit message decides the version:

| Commit message | Result |
| --- | --- |
| `feat: …` | next minor version |
| `feat!: …`, or a line `BREAKING CHANGE: …` | next major version (minor before 1.0) |
| `docs:`, `chore:`, `ci:`, `test:`, `style:`, `build:`, `refactor:` | no release |
| anything else | next patch version |

Run the *Release* workflow by hand to choose the version step yourself, for
example to go to 1.0.

Pull requests with the label `automerge` are merged by themselves once CI has
passed. So are minor and patch updates from Dependabot. Pull requests from forks
and changes to `.github` or `scripts` always need a person.

### Updating dependencies

Dependabot takes care of everything but the Python packages. To update those,
edit `worker/pyproject.toml` if needed and run, with
[uv](https://docs.astral.sh/uv/):

```bash
scripts/lock-python.sh
```

PyTorch is built for certain versions of CUDA and ROCm. They are named in that
script and in `internal/setup/gpu.go`; a test compares the two.

Then run the worker's tests and listen to a separated song: a new PyTorch can
change the sound.

## Licences

The program contains the
[Signalsmith Stretch](https://signalsmith-audio.co.uk/code/stretch/) library
(MIT) and the [Barlow](https://github.com/jpt/barlow) typeface (OFL). Demucs, Beat This! and
their models are published under the MIT licence. Releases and images include the
licences of all Go packages in `licenses`. The engine images for GPUs also
contain libraries from NVIDIA, AMD or Intel under their own licences, which are
beside the packages in `/opt/engine/venv`.
