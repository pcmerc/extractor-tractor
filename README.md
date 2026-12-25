# Extractor Tractor

Splits a song into separate tracks for vocals, drums, bass, guitar, piano and
everything else, so that you can mute your own part and play along.

- **Web application** with accounts and a practice player: mute, solo and volume
  for each track, 50 to 150% speed without changing pitch, key changes, looping,
  count-in, and export of your own backing track.
- **Sharing**: a private link that lets your bandmates open a song in the player
  and download its tracks.
- **Command line** for your own files.
- **One engine for both**, on the same machine or on another one with a GPU.
- **Practice coach** (optional): a chat beside the player that uses Claude or any
  model behind an OpenAI-compatible API, such as Ollama.

The separation is done by [Demucs](https://github.com/adefossez/demucs), an AI
model that runs on your own hardware. Recordings are never sent to anyone else.

## Command line

You need [ffmpeg](https://ffmpeg.org/download.html), Python 3.11 to 3.14, and
the program for your system from the
[releases page](https://github.com/pcmerc/extractor-tractor/releases). Then
install the engine once:

```bash
extractor-tractor setup
```

This downloads several GB, because PyTorch brings its GPU libraries along. On
Linux without an NVIDIA GPU, `setup -cpu` is much smaller.

```bash
extractor-tractor separate "My Song.mp3"
```

The tracks are written to the folder `My Song - stems`. Then make a backing
track without the guitar, a bit slower and two semitones lower:

```bash
extractor-tractor mix -mute guitar -speed 0.8 -key -2 "My Song - stems"
```

`-model` chooses what to split into:

| Model | Tracks | |
| --- | --- | --- |
| `6stem` | vocals, drums, bass, guitar, piano, other | The default. Piano can sound rough. |
| `4stem` | vocals, drums, bass, other | Cleaner, but guitar and keys stay together. |
| `4stem-hq` | vocals, drums, bass, other | Best quality, about four times slower. |

`setup` downloads the default model; `setup -models all` gets the others too.
Without a GPU, on four processor cores, the default takes a bit less time than
the song lasts. If something doesn't work, `extractor-tractor doctor` says what is missing.
macOS blocks downloaded programs that aren't signed; allow this one with
`xattr -d com.apple.quarantine extractor-tractor`. Macs with an Intel processor
can't run the engine, because PyTorch dropped them, but can use a remote one.

### Without installing anything but Docker

```bash
docker run --rm --network none --user "$(id -u):$(id -g)" -v "$PWD:/music" ghcr.io/pcmerc/extractor-tractor-engine separate -o /music "/music/My Song.mp3"
```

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

## Web application

### On your own machine

```bash
extractor-tractor user add YOUR-NAME
```

```bash
extractor-tractor serve
```

Then open <http://localhost:8080>.

### On the internet

You need a server with Docker, about 8 GB of memory and 15 GB of disk space, and
a domain name that points to it.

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

While this repository is private, its images are too: sign in first with
`docker login ghcr.io` and a token that has the `read:packages` scope, or build
them yourself with `docker compose build`.

`.env.example` explains the settings, including those for an NVIDIA GPU. All
limits, such as upload size and songs per day, are options of `serve`; see
`extractor-tractor serve -h`.

**Accounts:** `extractor-tractor user` lists, blocks and deletes accounts and
resets passwords. **Updates:** `docker compose pull`, then
`docker compose up -d`. **Backups:** the volume `extractor-tractor_data` holds
accounts and songs.

### Sharing songs

*Share* on a song's page creates a link. Whoever opens it gets the same player
and can download the tracks, but can't change or delete anything. The link works
until its owner stops sharing or the song is deleted.

By default only people with an account can open links. `SHARING=anyone` in
`.env` (or `serve -sharing anyone`) drops that condition, and `off` removes the
feature. Links that exist when you turn it off stop working, until you turn it
on again.

### Your responsibility

If strangers can use your site, you are responsible for what they upload. Songs
are private to each user unless they share them, and deleted after a week, which
limits the problem but doesn't remove it. Consider terms of use and a contact
address for complaints.

## Practice coach

Off by default. It answers questions about practising the song on the page. It
receives the questions, the song's title, length, tempo and tracks, and the
player's settings, never the recording. The page tells users where the answers
come from.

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

Then run the worker's tests and listen to a separated song: a new PyTorch can
change the sound.

## Licences

The program contains the
[Signalsmith Stretch](https://signalsmith-audio.co.uk/code/stretch/) library
(MIT) and the [Barlow](https://github.com/jpt/barlow) typeface (OFL). Demucs and
its models are published under the MIT licence. Releases and images include the
licences of all Go packages in `licenses`.
