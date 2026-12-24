# Infinite AI Radio

Endless AI-generated music, made on your own machine. Start it and music
plays. Type plain English while it plays - "calmer", "add vocals about
winning", "switch to piano" - and the music follows. No cloud, no API
keys, no subscriptions, nothing leaves the machine.

It is one Go binary that manages everything else: it installs the music
model, supervises it, makes songs ahead into a store that every listener
takes from, joins them with crossfades on the machine's own speakers, and
keeps the music going when the generator hiccups. There is a terminal
interface and a phone-first web remote, so the machine can sit in a
cupboard and the radio can live in your pocket.

[![the radio playing on the phone](assets/thumbs/remote-player.png)](assets/remote-player.png) [![the saved songs player](assets/thumbs/remote-saved.png)](assets/remote-saved.png) [![the words of the playing song](assets/thumbs/remote-lyrics.png)](assets/remote-lyrics.png)

[![settings](assets/thumbs/remote-settings.png)](assets/remote-settings.png) [![listener accounts](assets/thumbs/remote-users.png)](assets/remote-users.png) [![the login page](assets/thumbs/remote-login.png)](assets/remote-login.png)

- [What it sounds like](#what-it-sounds-like)
- [Requirements](#requirements)
- [Install](#install)
- [Running](#running)
- [Steering the music](#steering-the-music)
- [Sessions and presets](#sessions-and-presets)
- [Saving tracks and exporting MP3s](#saving-tracks-and-exporting-mp3s)
- [Listening from your phone](#listening-from-your-phone)
- [Desktop integration](#desktop-integration)
- [Configuration](#configuration)
- [Models and licensing](#models-and-licensing)
- [Troubleshooting](#troubleshooting)
- [Development](#development)
- [License](#license)

## What it sounds like

Complete songs, one take each, the audio exactly as the radio produced
it - full length, with the words written by the built-in lyric writer:

| Listen | Preset | What it is |
| --- | --- | --- |
| [nu-metal.mp3](samples/nu-metal.mp3) | `nu-metal` | heavy nu-metal, rap-sung verses into a shouted chorus, in English |
| [trap.mp3](samples/trap.mp3) | `trap` | modern trap, booming 808s and melodic rap, in English |
| [grind.mp3](samples/grind.mp3) | `grind` | energetic electronic rock, in English |
| [hard-rock.mp3](samples/hard-rock.mp3) | `hard-rock` | riff-driven arena hard rock, in Spanish |
| [pop-punk.mp3](samples/pop-punk.mp3) | `pop-punk` | fast pop-punk with a singalong chorus, in English |
| [funk-soul.mp3](samples/funk-soul.mp3) | `funk-soul` | 70s funk and soul with horns, in French |
| [liquid-dnb.mp3](samples/liquid-dnb.mp3) | `liquid-dnb` | fast, uplifting liquid drum and bass, instrumental |
| [night-drive.mp3](samples/night-drive.mp3) | `night-drive` | neon 80s synthwave, instrumental |
| [deep-house.mp3](samples/deep-house.mp3) | `deep-house` | warm groovy deep house, instrumental |

Reproduce any of them with `iar export --songs 1 --preset <name>` (the
Spanish and French takes add `--language es` / `--language fr`) - you
will get a different song, because every generation is its own roll of
the dice.

## Requirements

Infinite AI Radio is one static binary with no libraries to install
beside it. Almost everything below is about the **music engine** it
manages for you: that engine is a Python program the binary downloads,
installs into your home directory and supervises, and it is the part
that wants a graphics card and a few ordinary system tools.

**To run it**

- Linux with PipeWire or PulseAudio - playback goes through `pw-play` or
  `pacat`. No other platform is supported yet.
- An NVIDIA GPU with 8 GB or more of VRAM, and a reasonably current
  driver. Without one the music engine is impractically slow, though the
  radio itself runs on any machine with the tone engine (`--engine
  tone`), which plays simple tone songs through the whole pipeline. The
  engine installs its own CUDA build of PyTorch, so there is no CUDA
  toolkit to set up yourself.
- About 20 GB of disk space for the engine and the model weights.
- `ffmpeg` (built with libmp3lame) and its `ffprobe`, plus `git`, `curl`
  and a C compiler. `iar setup` uses them once to fetch and build the
  engine's Python dependencies; the player keeps using `ffmpeg`
  afterwards for MP3 encoding. Everything else, including the engine's
  own Python, is installed into your home directory without sudo.
- A local [Ollama](https://ollama.com) daemon with a small
  instruction-following model installed. Two of the radio's voices run
  on it: the steering interpreter, which turns what you type into
  structured, validated changes to the sound, and the lyric writer,
  which pens every vocal song's words before the music engine ever
  wakes. See [Running with less](#running-with-less) if you cannot run
  one.

`iar doctor` names anything missing. On Debian and Ubuntu, `make deps`
installs the lot with `sudo apt-get install -y`; on other distributions
use your own package manager.

**To build it from source**

- Go 1.26 or newer, and nothing else. The presets, the phone remote's
  entire interface and the pronouncing dictionary are compiled into the
  binary. You can skip this by [downloading a release](#install).

**Optional**

- [Tailscale](https://tailscale.com), to reach the phone remote from
  outside the machine.

### Running with less

Every piece above is what full-quality songs are made of, but the radio
degrades gracefully rather than refusing to play:

- **No Ollama**: steering falls back to a built-in deterministic
  interpreter, and the music engine's own planner invents each song's
  words from the theme. Everything works; the lyrics are noticeably
  simpler than the lyric writer's.
- **No GPU**: `--engine tone` plays short tone songs made by the
  player itself, through the same store, ladder, phone and exports;
  music generation is impractically slow without a card.

## Install

A static binary for `linux/amd64` and `linux/arm64` is published on the
[releases page](https://github.com/zoffixznet/infinite-ai-radio/releases), with a
`SHA256SUMS` file beside it:

```sh
tar xzf iar_1.0.0_linux_amd64.tar.gz
cd iar_1.0.0_linux_amd64
./iar setup      # one-time: install the music engine and download models (~18 GB)
./iar
```

Or from source:

```sh
make deps        # check system tools (Debian/Ubuntu: installs missing ones)
make build       # build ./iar
make setup       # same one-time engine and model install
make install     # optional: copy the binary to ~/.local/bin
```

`setup` is resumable - if the download is interrupted, run it again and
it continues where it stopped. It never uses sudo. The examples below use
`./iar`; once the binary is on your `PATH` it is just `iar`.

## Running

```sh
./iar
```

That is all. A bare `./iar` starts on the `nu-metal` preset;
`default_preset` in the [configuration](#configuration) picks a
different one. The first song takes a minute or so to make; after that
the store fills ahead of you, and a restart plays from it at once.

The best way to drive the radio is the **web interface** - the station
picker, live lyrics, per-song saving, seeking and a bank of songs kept
on the phone itself all live there, and it beats the terminal even on
the machine itself:

```sh
./iar remote setup   # once: create your login (email + password)
./iar --remote       # start the radio with the web interface on
```

Open the printed URL - `http://localhost:8246` on the same machine, or
the Tailscale address from your phone ([Listening from your
phone](#listening-from-your-phone) has the full flow). `--remote`
starts the machine as a station with its own player switched off; type
`play` in its terminal to also hear it locally, or just run `./iar`
plus `"remote": {"enabled": true}` in the configuration to have
speakers and web together.

The other flags:

```sh
./iar "dark techno"          # start straight from a prompt
./iar --preset lofi-study    # start from a built-in preset
./iar --session gym-grind    # resume a saved session
./iar --engine tone          # tone songs instead of music, no GPU needed
./iar --telemetry            # add a CPU, memory and graphics-card readout
./iar --plain                # line-based interface (used automatically in pipes)
./iar presets                # list the built-in presets
./iar doctor                 # check your environment
./iar engine stop            # stop the engine now and free GPU memory
```

Quit with `quit` or Ctrl+C. Only one player runs at a time; a second one
refuses to start and says so.

The engine is woken only when there is work: songs are planned and
rendered in batches into the song store on disk, and between batches the
engine shuts down completely, giving back all of its graphics and system
memory while every listener plays on from the store. Once the store is
stocked, nothing more is made until the listeners have taken enough
songs to bring it under its wake mark - hours, with one phone
listening, and for ever with nobody listening. A relaunch with songs
in the store plays immediately without touching the graphics card at
all.

`--telemetry` adds a readout of the processor, memory and graphics
card. The share marked `radio` is everything working for the radio at
that moment - writing a batch's words is the engine working as much as
rendering is, so the writer counts while the words are being written -
and the `models` row names what is on the card for the radio, or says
the engine is asleep and why: the store is stocked (how many songs are
in it, how much music that is, and the level it wakes below), or the
next batch is not due yet. The `gen` row says what is being made right now - the
words being written, the engine waking for the next batch, the next
track rendering - and `shared` names whatever else is on the card.

## Steering the music

While music plays, type what you want and press Enter:

```
make it more energetic
calmer
switch to piano
add vocals about winning
no vocals
switch to piano
```

The player switches to the newly steered sound as soon as the first
track matching it is generated - with a warm engine that is typically
tens of seconds, not the end of the current track.

Steering has real semantics, not just word-appending:

- "less guitars" dials guitars down a notch without banishing them
  (repeat it to go further); "no drums" (or "without", "remove",
  "drop") removes the thing everywhere and tells the model to avoid it
  from then on; "more synths" (repeatable) raises the emphasis.
- Mood words replace their opposites: "calmer" also withdraws
  "energetic" if you asked for that earlier.
- "120 bpm", "faster", "slower", "in C minor", "3/4 time" and
  "vocals in Spanish" set tempo, key, meter and vocal language as hard
  constraints the engine honours directly.
- Repeating a request already in effect changes nothing (and says so)
  instead of throwing away the songs made ahead.

Steering accumulates: "calmer" then "no drums" gives you calm, drumless
music. `clear` wipes the accumulated steering and returns to the
session's base sound, and `new <prompt>` starts a fresh session from a
prompt.

### Lyrics

Vocal tracks get their words from a pluggable lyric writer; two are
built in:

- `scribe` (the default) plans each song before writing it: it pins the
  song's subject down to concrete images, gives every section its own
  job and its own rhyme sound, writes one section at a time, and checks
  every draft against a pronouncing dictionary - syllable counts, rhyme
  schemes, clichés, repetition budgets and whether each section keeps to
  the song's own plan - sending corrections back for anything that
  fails. Lines that should rhyme are first written in the writer's own
  words; a pair that misses is sent back with everyday words that rhyme
  with the line it keeps, and a near rhyme passes, so a line is not
  bent around an odd word for the sake of a perfect one. A section gets
  four tries; when none of them keeps every rule, the try that came
  closest is sung, the earliest when two tie. The dictionary
  machinery is English-only; in any other sung language scribe writes
  in one pass.
- `smoothbrain` writes each song from one quick prompt: no plan, no
  revision. Faster and much simpler; pick it when you want words on a
  budget.

`lyrics` shows the active writer, `lyrics smoothbrain` switches, and the
choice is saved with the session. Lyric writing runs through Ollama;
without a daemon the engine's own planner invents words from the theme
instead.

**What each song is about.** A session's theme - "add vocals about
winning", or a preset's own - is a handful of words, and a writer asked
for a song about the same handful of words every time writes the same
song every time. So before any words are written, the theme is turned
into *premises*: short paragraphs, each a fuller take on the theme from
one angle - what this song is about, its mood, and what it keeps coming
back to - written to suit the session's music. Every song is written
from a premise of its own: a session about defiance gets a song about
the day the answer was finally no, one about the people who said it
could not be done, one about the quiet before standing up, rather than
song after song about fire and chains. A premise says what a song is
about and nothing about how to tell it: whether a song has a narrator,
characters or a place stays the writer's choice, made from the topic
and the music as it always was. A session with no theme gets premises
drawn from the mood of its music. Premises are always written in
English; the song is then written in whatever language it is sung in.

Premises come from the same Ollama model as the words, eight at a time,
as part of writing the song words. Each batch starts from angles the
model listed for the theme and is told what was written before it, and
every premise is checked: one that repeats an earlier premise, only
gives the theme back without adding to it, names the genre or describes
the instruments instead of the song, or is too short or too long is
thrown away. The ones not yet used are kept per theme in
`premises.json` in the data directory, so a restart - or coming back to
a theme from last week - picks up where it left off. When no premise
can be had (the model wrote none that passed), the songs take the
theme's comma-separated parts in turn, one per song - "inner fire",
then "defiance", and round again - and the writing carries on; premises
are tried for again ten minutes later. The premise a song was written
from is recorded with it in `songbook.jsonl`.

The first song of a session, or of a theme the radio has no premises
for yet, is not kept waiting for all that: it gets three premises from
a single short request, and if even those are not written within twenty
seconds it is written from the first part of the theme. The round of
songs that follows fills the pool the usual way. A premise whose lyric
sheet had to be dropped (see below) goes to the back of the line, and
is set aside for good if a second sheet written from it is dropped too.
`iar export` writes premises of its own for the songs it renders: it
reads `premises.json` to stay off what the radio's songs were about,
takes nothing from it and never writes to it, so it can run while the
radio plays.

Two more things keep one session's songs apart. The writer remembers
what the last 20 lyric sheets in each language were made of and is
handed the words they wore out - at most six - as words to write the
next song without: an image ("chain", "wall") once a third of the
sheets carry it, a plain everyday word ("stands", "slow") only once
two fifths do, and the words no line can do without ("know", "feel")
never. A song whose hook or title is made of one of them may still
sing it. After a restart that memory is read back from the songbook.
`scribe` holds its English songs to those words as it plans and writes
them. A song written in one pass - any language other than English,
and anything from `smoothbrain` - is checked once it is written: a
sheet built on three or more of the worn words is asked for once more,
and of the two sheets the one that uses fewer of them is sung. (Not
while the music engine is rendering beside the writer, where a second
sheet would take too long.)

And every sheet is checked for runaway repeats once it is written,
whichever writer and language it came from: within a line, a phrase of
up to four words that follows itself more than three times keeps
three, and a line that follows itself more than four times keeps four.
In a language written without spaces - Chinese, Japanese, Thai - the
phrase is one to eight characters. A chorus that sings its hook four
times running is left exactly as written. A sheet that was little more
than the repeat - over half its lines gone, or too little left to be a
song - is asked for once more, and dropped if the second is no better:
no song is made from it.

Songs are named from their own words, in the same breath as the words
are written - before the song is planned, rendered or heard. The name
travels with the song into the plan, onto the disk beside the audio,
and out to every screen, so a song is never nameless and never renames
itself while you are listening to it. A song whose words the engine
invented (the opener after a change, when nothing is written ahead yet)
takes a name from its own description instead, and keeps it. The only
thing that ever changes a name afterwards is you, with the pencil.

### Sung languages

Left alone, the engine sings in whatever language it feels like. Two
separate things decide otherwise:

```
languages English, Russian, French, Bisaya (Cebuano)   # what your radio offers
languages +Russian     # this session sings Russian
languages -Russian     # ...and now it does not
languages none         # this session asks for no language; the engine picks
```

The **offered list** is your radio's, saved in the configuration and
unchanged by anything you play. **Which of them a session sings in**
belongs to the session, exactly like its prompt: `gym-grind` can be
Tagalog-only and `night-shift` Russian-only, and switching between them
gives you each one's music. Editing the offered list therefore changes
nothing that is playing - it only changes what you can switch on next.

Because the languages are part of the session, changing them branches
it, the same as a steer: what you had keeps its name, the change plays
on under a new one. A session that names no language sings in whatever
the engine picks - which is what you get from a preset that carries no
language of its own; one that does (most of the vocal presets say
English) starts its session singing that, and the switches show it.

If you take a language out of the offered list while a session sings in
it, the session goes on singing it: it was saved that way. That
language's switch stays visible, marked as one your radio no longer
offers, so you can turn it off - and once you do, it is gone from the
list. The phone shows those in a different colour.

Languages the engine has no tag for still work best-effort (the words
are written in that language and sung without a language hint), and the
`languages` listing says which ones those are. Steering a language by
hand ("sing in French") pins the session to it; flipping a switch
releases the pin and drops the songs made ahead.

### Terminal commands

Besides steering text, the terminal interface takes the commands below,
typed at the same prompt. A leading slash is optional: `skip` and
`/skip` do the same thing.

| Command | Effect |
| --- | --- |
| `clear` | wipe the steering context |
| `new <prompt>` | fresh session from a prompt |
| `save [prev] [tag]` | save the playing (or previous) track as MP3, filed under a tag |
| `name <name>` | save the current session under a name |
| `sessions` | list presets and saved sessions |
| `load <name>` | resume a saved session |
| `preset <name>` | switch to a built-in preset |
| `delete <name>` | delete a session or hide a preset (asks first) |
| `delete autos [days]` | delete the sessions nobody named (asks first) |
| `mp3 <minutes> [file]` | export minutes of the current vibe to MP3 |
| `skip` | jump to the next track on this machine's speakers |
| `loop` | repeat the track playing on this machine until toggled off |
| `pause` / `resume` | pause or continue this machine's output |
| `play` / `stop` | switch this machine's player on or off; the radio keeps making songs |
| `restart` | empty the song store and start generating over, session kept |
| `volume <0-100>` | set output volume |
| `lyrics [name]` | show or switch the lyric writer |
| `languages [list]` | show or set the offered languages; `+X`/`-X`/`none` switch this session's |
| `status` | engine, store and session status |
| `help` | list commands |
| `quit` | exit |

### Play and stop

`stop` switches this machine's player off: nothing comes out of its
speakers and it takes nothing from the store, which goes on filling
for the phones exactly as before. `play` switches it back on, from the
song it was on. That is all the switch does - the radio itself never
sleeps on a command. It sleeps on its own: once the store is stocked
to its wake mark (`buffer.reserve_songs` untaken songs plus
`buffer.low_minutes` of music), no batch is due and the engine sleeps
until the listeners have taken enough songs to bring it under, so a
machine left running overnight with nobody listening makes nothing
overnight. `--remote`
starts with the player off, because a machine started as the station
should not play the first song into whatever room it sits in.

### Starting generation over

`restart` throws away every song in the radio's store and starts
generating again from the first rung of the batch ladder: one quick
song, then a small batch, then deeper ones as the sound settles. The
session, its steering and your saved songs are untouched - only the
songs in the store go. It is for the evening when the eighty
songs already rendered are not the ones you want to hear, and the only
way to get a fresh run out of the same settings was to load a different
preset and load this one back, which threw the steering away and took
as long as a cold start. Nothing goes quiet: the song in the speakers
plays on, and the radio crosses over the moment the first fresh song is
ready. The phone remote has the same button under **Settings -> The
radio itself**, and `iar buffer clear` does the same to a stopped radio.

## Sessions and presets

Everything you type is persisted automatically; you never have to save,
and a restart carries on with the session that was playing rather than
starting something new. `name gym-grind` gives the current session a
name, and `./iar --session gym-grind` (or `load gym-grind` inside)
brings that vibe back at any time. Session files are plain JSON in your
data directory.

**Changing the sound branches the session.** A steer, a language switch,
a different lyric writer, `clear` - anything that changes what is being
generated - leaves the sound you had under its own name and carries on
under a new one, named after where it came from
(`gym-grind-20260904-231500`). If the change is not an improvement,
`load gym-grind` puts the old sound back and you can try something else
from there. The acknowledgment names the session it kept, so you never
have to go looking. Changes made before the sound has produced a song -
three steers while the first track is still rendering - stay in one
session rather than leaving a trail of sounds nobody heard, and a burst
of changes within 30 seconds of each other makes one branch, not one
per tap.

A session you named and one that was named for you work the same way in
every respect: both resume, both can be loaded, both are listed. The one
difference is that the generated ones accumulate - one per change - so
there is a single gesture that clears them out: `delete autos` in the
player, *Delete all* on the phone's **Auto-saved** band, or
`./iar sessions delete-auto` from a shell. `delete autos 7` (or
`--older-than-days 7`) keeps the recent ones. Whatever is playing, and
anything you named, is never touched. `sessions` lists everything.

Twenty-one presets ship built in, grouped by energy - pick a feeling first
and steer the genre later. They behave like read-only sessions: starting
one seeds a fresh session you can steer and name.

| Group | Presets |
| --- | --- |
| high-energy | `grind` · `hard-rock` · `liquid-dnb` · `nu-metal` · `pop-punk` · `trap` |
| upbeat | `chiptune` · `deep-house` · `funk-soul` · `sunshine-pop` |
| cruise | `boom-bap` · `epic-score` · `night-drive` · `reggae-dub` · `roadhouse-country` |
| chill | `chamber-strings` · `deep-focus` · `jazz-club` · `lofi-study` |
| sleep | `sleep` |

`./iar presets` describes each one. A preset can be deleted like a
session; `./iar sessions restore-presets` brings them all back.

## Saving tracks and exporting MP3s

When a track lands just right, type `save` and it is written as a
high-quality MP3 into the snippets folder, with the song's title, genre
line and lyrics in its tags. `save prev` captures the previous track for
when it clicks a moment too late; `save gym` files it under a tag, and
tags become folders (`snippets/gym/`). Saving never interrupts playback,
and saving the same track twice is a friendly no-op.

`mp3 20` renders a mix of the current vibe in the background,
generating only while no batch of the radio's own is due, so the music
never stutters. Exports are made of whole songs, never cut mid-song - a
vocal song runs as long as its words call for, an instrumental for
`track_seconds` - so a 20-minute ask may run up to one song longer. The same thing works
headless, where `--songs` renders an exact count instead and
`--language` picks the sung language:

```sh
./iar export --minutes 20 --preset sleep
./iar export --songs 1 --preset nu-metal --out banger.mp3
./iar export --songs 3 --preset hard-rock --language es
./iar export --minutes 30 --session gym-grind --out ~/Music/grind.mp3
```

A headless export works exactly like the radio: the lyric writer pens
every vocal song's words while the graphics card is still free, then
the engine wakes and plans and renders them. Exports are capped at 180
minutes or 40 songs per run.

## Listening from your phone

The web remote is a phone-first page that plays the radio's songs from
the phone's own bank, with the playing song and its words, the shared
steering context, a station picker, save buttons, and a player for the
songs you have saved.
Everything needs a login, and the first account is created in the
terminal:

```sh
./iar remote setup   # create the first admin (email + password)
./iar --remote       # start as the station: remote on, its own player off
```

With `--remote` the machine is the station, not the listening room -
type `play` in its terminal to also hear it locally. The player prints
the URL to open. Everything sits behind the login. The page can be
installed as an app from the browser menu ("Add to Home screen").

For safety the remote binds only to localhost and, when the machine has
one, its Tailscale address - never your LAN or the internet unless you
add addresses to `remote.bind`. The intended setup is a private
[Tailscale](https://tailscale.com) network:

1. Install Tailscale on the computer (needs sudo) and sign in.
2. Install the Tailscale app on the phone, same account.
3. `./iar remote setup`, then `./iar --remote`.
4. Open the printed `http://100.x.y.z:8246` URL on the phone, log in,
   tap play.

To also reach it on your home LAN, add the machine's address to
`remote.bind` (`"bind": ["0.0.0.0"]` listens everywhere the machine
is):

```json
{ "remote": { "enabled": true, "bind": ["192.168.1.20"] } }
```

Security, plainly:

- Logins happen over plain HTTP. Tailscale encrypts everything between
  the devices, so that is fine on the tailnet; on your own LAN it is
  your call. Never expose the port to the public internet without TLS
  in front of it - behind such a proxy the login cookie is marked
  secure automatically.
- A login lasts 30 days of inactivity (it is a radio). Changing or
  resetting a password logs every other device out.
- Failed logins are rate-limited per address and per account, and the
  page never reveals whether an email exists.
- Requests whose Host or Origin is not an address the remote listens on
  (or an entry in `remote.allowed_hosts`) are refused - a cross-site and
  DNS-rebinding defense.

### On the phone

The phone plays from its own bank: it takes whole songs from the
radio's store ahead of time and plays them back-to-back at its own
pace, so the music keeps going through minutes of dead signal, and
nothing is streamed. How much it keeps is a per-device choice under
Settings, from one song ahead on metered connections to about 45
minutes - or, on the Ultra setting, about three hours for a flight or
a long dead zone (a phone that runs out of room says so rather than
failing quietly). That one choice governs your saved songs as well, so
*Maximum* means the same depth in both modes.

The radio's store lists every song it holds in the order they were
made, the ones other listeners have already taken first. A phone takes
the songs it lacks and has not heard, in that order: a fresh one starts
with what the others have already heard and works forward, so it only
makes the radio generate once it has caught up. Taking a song is what
tells the radio to make more. The phone remembers what it has heard
across reloads - a phone's browser reloads a page by itself when it
wakes a tab it had put to sleep - so a bank of songs heard days ago
counts as nothing ahead, the next new song is taken at once, and a
heard song is replayed only when nothing unheard is on the device and
the radio has nothing new to give; the device-bank line says so when
that is the case. That memory is shared by every tab of the page,
names each song by the fingerprint of its bytes rather than its id
alone, and counts the songs already on the phone the first time it
keeps one as heard. The listing the phone checks every ten seconds
carries names, lengths and hashes only, is compressed, and when
nothing has changed the radio answers "unchanged" rather than sending
it again, so the check costs next to nothing beside a song download.

Play starts from the songs that are already there. The device makes
sound out of its own bank first and asks the radio what is coming next
afterwards, so a bank built for a dead zone starts playing inside one -
on a signal that has gone, and on the worse kind that is present and
carries nothing. Songs the radio's store has since let go of stay
banked and stay playable, and reopening the page keeps them; steering the radio
somewhere new retires them, because that is the moment you have said
you want something else. "Offline" in the status line means the radio
itself cannot be reached - one slow song-list check does not count,
and the connection line and the status line agree.

The big button is Play and Pause. A pause keeps the song: it stays on
the phone at the place you paused it, the bank keeps filling behind
it, and Play carries the same song on from that place - from the page,
the lock screen or the car. The phone writes down which song it is on
and how far into it every few seconds, so a page that comes back -
reloaded by a tap, or by a browser that put the tab to sleep and woke
it - carries on in the same song rather than starting the next one;
reloaded while paused, it stays paused until you press Play. A pause
pressed while the trouble beeps sound between two songs holds the next
song at its top, named and ready for Play. Next
while paused plays the next song. A song that ends or is skipped takes
its place with it, and one that has since left the phone gives way to
the next, with a word about it.

The Next button skips only on that device; other listeners and the
machine keep their own place. Next also means *not this one*: the
skipped song is deleted from the device and never downloaded or played
again, so a device with nothing else ready sounds the trouble beeps and
waits for the radio rather than starting the song you have just
rejected over from the top. Skipping is faster listening, and the phone
tells the radio how much it skipped, so the next batch of songs comes
sooner. The Loop button works the same way: when a track is a keeper,
tap it and the song repeats until you tap again, on this device alone.
Skipping, steering or changing the session turns the loop off, since
each of those means "move on".

A seek bar sits on the player bar, above the buttons, so it is under
your thumb wherever the page is scrolled to: the songs are whole files
on the device, so you can jump anywhere in them. Below it the page
counts what is banked on this device, and the *Flush* button next to
that count dumps the bank and takes fresh songs from the radio. The
Saved screen's player has a bar of its own, and a saved song always
rewinds.

**Preload songs for the inactive mode** is off by default. Switched on,
the device keeps a few saved songs ready while you are on the radio,
and a few of the radio's songs ready while you are on the saved ones,
so moving between the two away from a good signal plays straight away
instead of waiting. It is deliberately shallow - a handful either way,
not a second full bank - because it spends data on music you may not
listen to.

**Audio cues for trouble** are on by default. A radio that quietly
repeats itself looks exactly like a radio that is working, so when the
music stops arriving and the same song comes round again, the sound
ducks for six soft beeps and comes back. It repeats at most every few
minutes, and switching it off in Settings is one tap.

Saving from the phone captures what *you* are hearing - this device's
song, which may trail the machine's speakers by hours. The radio saves
it from its own store if it still has it, and otherwise asks the phone
for its copy, checks the bytes against the record it kept of the song,
and saves them under the name and words it recorded. The song's own
name carries the answer: **Saving:** in front of it from the
moment you ask until the radio has the song, then **Saved:** for as long
as that song plays - on the page and on the car screen alike, rather
than a confirmation you had to be looking at the right second to catch.
A save that cannot reach the radio at all, in a tunnel or on a mountain
road, is queued on the device and goes through by itself when the signal
comes back; the radio writes saves one after another, so the several a
phone delivers at once are all kept, in the order they were asked for,
each as one file, and a save waiting its turn keeps its song even if
the store lets it go meanwhile. A save that reaches the radio just as
it is shutting down stays queued on the phone and goes through once
the radio is back. A copy sent from the phone over a slow connection
is given whatever time it needs; only a transfer that stops moving is
given up, to be tried again later. The radio can save a song long after it has played it - a
played song stays in the store for as long as `buffer.songs` allows,
and the radio's book remembers every song it ever made - so a phone
playing its own copy well behind the speakers can still save what it
is hearing. A queued save waits up to a day for the radio to come back
into reach; past that the phone says it has given up instead of
retrying for ever.

The pencil beside the song's name renames it, so a name you disagree
with can be fixed while the song is still playing instead of from the
saved list, which means leaving the live page and stopping the radio.
The new name is the last word: it replaces the name everywhere the song
is kept - the store's listing other devices read, and the radio's book
of every song it made. If you had already saved that song, its file is
renamed on disk too, tag and all.

Settings opens on the build the page came from, under the heading. The
machine prints the same string when it starts (`iar: Infinite AI Radio
v1.2.0-4-g1a2b3c4`) and `status` in the terminal repeats it, so after a
rebuild you can tell at a glance whether the page in your hand came
from the binary that is running - a tab left open across a restart
still shows the version it was served.

The page publishes media-session metadata, so lock screens, Bluetooth
displays and car interfaces show the song's title and genre line with
working play, pause and next buttons, and a progress bar that follows
the song and can be dragged to a place in it. Android Auto draws
fast-forward and rewind where previous and next used to be, and the
icons cannot be relabelled: on the radio those two buttons do the
radio's jobs - fast-forward skips, and rewind saves the song when that
setting is on - exactly as next and previous do from a headset or the
lock screen. The car sends those two buttons as a seek to a spot ten
seconds away rather than as the buttons themselves, and the radio
tells that apart from a drag of the bar, which still seeks. In the
saved-songs player they seek by ten seconds, as the icons say. Pause
there is the same pause as
on the page: the song stays where it is, the car keeps showing it as
paused, and the car's play button carries it on - so a car can start
the music again without the phone in hand. The car's stop button is
the full stop. When the radio itself cannot be
reached, the song's name is prefixed there with `[X]`: a phone playing
out of its own bank looks exactly like one the radio is still feeding,
right up to the moment the bank runs out, and a car screen has room to
say so and nothing else. Browsers refuse to autoplay on an
untouched page, so after a reload the next tap anywhere starts the
audio. Installing the page as a web app removes even that, though only
over HTTPS; on the plain `http://` tailnet address the one-tap start is
how it works.

Two car conveniences live under Settings, remembered per device:

- **Car rewind button saves the track.** An endless radio has no
  meaningful "previous", so the car screen's ten-second rewind button,
  and previous on the steering wheel or a headset, double as
  save-what-I-am-hearing, confirmed by the "Saved:" marker in front of
  the song's name, which stays there for the rest of the song. It
  captures every previous-track input, a voice assistant's "previous
  song" included. Switched off, those buttons do nothing on the radio;
  fast-forward and next skip either way. In the saved-songs player,
  previous keeps its normal meaning.
- **Carry on playing when the page reopens.** After a reload, or the
  car opening the page again, the radio carries on by itself if it was
  playing when the page went away; switched off, it waits for Play. A
  paused radio stays paused either way - one you paused, and one the
  phone paused because the car or the headphones went away - until
  you or the car's play button carry it on, never because the page was
  looked at, so a phone taken out of a pocket in a shop stays quiet.
  Hands-free resume when the car reconnects needs Android Auto's
  "Automatically resume media" setting, and after a long stop the
  phone's battery management can require one tap.

### Saved songs

The remote's **Saved** mode plays your saved songs entirely on the
phone; the radio and the machine's speakers are untouched. It
leads with the song playing, laid out the way the live page lays out
its own: the name at the top of the screen with its genre, language and
tag on the line under it, and the position row down on the player bar
where your thumb can reach it from anywhere in the list. A saved song is
a whole file, so that slider rewinds - play one from the list and drag
to find the part you liked, without scrolling to the top and back.

Tick the tags and sung languages you want and it loops through the
checked songs forever; uncheck a song to skip it without deleting
anything. The transport bar under it has the same shape as the live
one, loop button and all, in the same places: **Loop** sits beside
**Next**, where the live bar keeps its own beside Skip, and wears an
accent ring while it is on - that one song plays over and over until
you tap it again. Prev and Next turn it off too, since each of those
means "move on".

Each row's own button plays that song and turns into a pause while it
is the one playing, so a tap is always answered. Tapping the rest of
the row opens the song's panel: full lyrics, details, and buttons to
download, rename, move or delete it. Renaming here works the same way
as the pencil on the live page: the file and its title tag both change.

Saved songs are banked on the device exactly like the radio's, to the
same buffering level under Settings, so a song starts on the tap
rather than loading first and the next one is ready before it is
needed. With *Maximum* chosen and a handful of songs saved, that is all
of them. The line under the player counts what is ready, and songs you
delete from the radio leave the device with them.

On disk, a saved song's file is named after its title with the sung
language's tag before the extension
(`20260101-120000-tumutunaw-ang-selyo.tl.mp3`), and the full lyrics sit
next to the MP3 in a `.txt` with the same base name.

### Accounts and permissions

Every listener has an account; the email address is the login, and only
the account holder ever knows the password. Admins manage everything on
the **Users** page: adding a user produces a one-time invitation link
(expires in 7 days) to send by text or chat - the person opens it,
chooses a password, and is in. The link carries the address you created
it from, so make it from a browser on the same route the invitee will
use (the tailnet address for tailnet users, the LAN address for LAN
users). Four independent permission switches per
account: *admin* (manage users, delete sessions and saved songs, edit
the language list), *can steer*, *new prompts* (start prompts, load
sessions and presets), *can save*. Listening needs none of them. The
page only shows the controls an account may use, and the server refuses
the rest either way.

Password resets are one-time links an admin hands out (24 hours, the
user picks the new password). You cannot delete your own account, and
the last admin can neither be deleted nor demoted; a locked-out sole
admin recovers with `./iar remote setup` in the terminal. Accounts live
in owner-only JSON files under the data directory.

Optionally, point `remote.smtp` at any mail provider and invitation and
reset links are emailed as well; `./iar remote test-email
you@example.com` checks the setup. With no email configured you pass
links on yourself, and nothing is missing.

```json
{ "remote": { "smtp": {
    "host": "smtp-relay.example.com", "port": 587, "tls": "starttls",
    "username": "your-login", "password": "your-smtp-key",
    "from": "radio@example.com" } } }
```

## Desktop integration

Infinite AI Radio appears as a regular MPRIS media player, so media
keys, KDE's media controls, KDE Connect and `playerctl` all work:

```sh
playerctl --player iar play-pause
playerctl --player iar metadata xesam:title
```

## Configuration

Configuration is optional: the player runs with none at all. To tune
it, create a JSON file at the path shown by `iar doctor` (usually
`~/.config/iar/config.json`) with only the keys you want to change;
everything else keeps its default. The complete set, with defaults:

```json
{
  "engine": "acestep",
  "player": "auto",
  "track_seconds": 150,
  "crossfade_seconds": 3,
  "volume": 80,
  "pipe_latency_ms": 200,
  "normalize_loudness": true,
  "mp3_quality": 0,
  "snippets_dir": "",
  "lyrics_generator": "scribe",
  "vocal_languages": [],
  "default_preset": "nu-metal",
  "log_max_mb": 20,
  "engine_log_max_mb": 50,
  "remote": {
    "enabled": false,
    "port": 8246,
    "bind": [],
    "allowed_hosts": [],
    "smtp": {
      "host": "",
      "port": 0,
      "username": "",
      "password": "",
      "from": "",
      "tls": "starttls"
    }
  },
  "acestep": {
    "port": 0,
    "idle_minutes": 15,
    "lm_model_path": "",
    "lm_backend": "auto",
    "inference_steps": 12,
    "thinking": true,
    "max_track_seconds": 300,
    "repo_url": "https://github.com/ace-step/ACE-Step-1.5",
    "tag": "v0.1.8"
  },
  "buffer": {
    "songs": 72,
    "reserve_songs": 80,
    "low_minutes": 45
  },
  "ollama": {
    "enabled": true,
    "gpu_layers": 0,
    "url": "http://127.0.0.1:11434",
    "model": ""
  },
  "sessions": {
    "auto_retention_days": 0
  }
}
```

### Top level

- `engine`: `"acestep"` (AI music, default) or `"tone"` (short tone
  songs made by the player itself, no GPU needed). The `--engine` flag
  overrides per run.
- `player`: `"auto"` picks the best available backend (currently the
  pw-play/pacat pipe). `"pipe"`, `"null"` (silent, realtime-paced) and
  `"file"` (raw PCM to a file, used with `--player-file`) are mostly for
  scripting and tests. The `--player` flag overrides per run.
- `track_seconds` (30-300): the length asked for when a length has to
  be named - the short first track that gets music playing sooner, and
  MP3 exports measured in minutes. Ordinary tracks do not follow it:
  every song's length comes from the song, bounded only by
  `max_track_seconds`. A vocal track's length follows its words, and an
  instrumental's is chosen by the engine's planner to suit the piece.
- `crossfade_seconds` (0.5-10): equal-power crossfade between tracks on
  this machine's speakers and in MP3 exports.
- `volume` (0-100): initial output volume for this machine's own
  speakers; phones play from their own banks and are not affected. A
  machine started with `--remote` has its own player off until `play`
  is typed; enabling the remote through the config file alone changes
  nothing.
- `pipe_latency_ms` (20-2000): how much buffering the system audio
  player is asked for. Larger values ride out heavy system load at the
  cost of a slightly slower response to volume/pause.
- `normalize_loudness`: level every generated track to a consistent
  loudness (peak-safe) before it goes into the store.
- `mp3_quality` (0-9): libmp3lame VBR quality for the songs in the
  store - the very files phones download and saving copies - and for
  exports and saves made from this machine's speakers. 0 is best (the
  default), 9 is smallest; raising it shrinks the store and every
  download at the cost of quality.
- `snippets_dir`: where the `save` command writes captured tracks, one
  subdirectory per tag (`untagged/` for saves without one). Empty means
  `snippets/` under the data directory.
- `lyrics_generator`: which lyric writer pens the words on vocal
  tracks: `"scribe"` (default; plans, drafts and revises against
  dictionary-checked rhyme, syllable, repetition and topic rules) or
  `"smoothbrain"` (a quick one-shot prompt). This sets the
  default for new sessions; the `lyrics` command and the phone remote
  switch it per session at runtime. Lyric writing uses Ollama; without
  a daemon the engine's own planner invents the words.
- `default_preset`: the preset the radio starts on when you run `iar`
  with no `--preset`, `--session` or prompt. Empty starts from the
  built-in fallback sound instead. A name that no longer exists is
  logged and falls back rather than stopping the radio.
- `vocal_languages`: the languages your radio offers for sung vocals,
  written the way you would say them: `["English", "Russian",
  "French", "Bisaya (Cebuano)"]`. This is the list to pick from, not
  the choice itself: which of them a session sings in is saved with the
  session, so loading one sings what it was saved with. A session that
  names none - and the default, an empty list - leaves the choice to
  the music engine. Each song picks one of the session's languages at
  random, so the same one can come up twice in a row. The `languages`
  command and the phone remote's Settings edit this list and write it
  back here; `languages +Russian` and the switches on the Live screen
  change the session instead.
  The music engine publishes about fifty language tags but never checks
  a request against the list, and the model behind it knows more
  languages than the list names - Cebuano among them, asked for by its
  own tag. Anything it does not know still works: the words are written
  in it and sung with no tag at all. On tracks where the engine writes
  the words itself, the tag decides which language they are written in,
  so a near-miss tag gets a different language rather than an accent.
  A language steered in by hand ("sing in
  French") pins the session to it and outranks its list; a preset that
  names a language of its own seeds the list instead, so the switches
  show it. Flipping a switch releases that pin, drops the songs made
  ahead and starts generating in the new languages.
- `log_max_mb` and `engine_log_max_mb`: how large, in megabytes, the
  radio's log (`logs/iar.log`, default 20) and the engine daemon's log
  (`logs/engine-daemon.log`, default 50) may grow. Past its cap a log
  is moved aside to `.1`, the previous `.1` becomes `.2`, the older
  copy is dropped, and a fresh file starts - while the radio runs, with
  no restart. The smallest cap is 1.
- `buffer_tracks` is no longer used: the songs ahead of every listener
  live in the store on disk (see the `buffer` section). The key can be
  deleted.
- `vocal_languages_off` is no longer used. Which languages are sung
  lives in the session now, so that loading one sings what it was saved
  with; sessions written before that are converted the first time they
  are loaded. The key can be deleted.

### remote

The phone remote (page + the radio's songs served to the phone's bank + saved-songs player); see [Listening from your phone](#listening-from-your-phone) for the
full flow. Every
request needs a logged-in account (`iar remote setup` creates the first
admin; the Users page does the rest).

- `enabled`: turn the remote on (the `--remote` flag does the same for
  one run).
- `port`: the HTTP port (default 8246).
- `bind`: extra addresses to listen on, as a list (a plain string also
  works and means a one-element list). Binding is additive: localhost
  and the machine's Tailscale address are always kept, and every
  address you bind is automatically accepted in URLs. `"0.0.0.0"`
  listens on every network the machine is on and auto-allows the
  machine's own interface addresses. Remember that logins travel in
  clear text over plain HTTP: fine on the tailnet (encrypted), your
  call on a home LAN, never on the public internet without TLS in
  front.
- `allowed_hosts`: extra hostnames or IPs clients may use in the URL
  (the remote rejects unknown Host and Origin values as a
  DNS-rebinding/cross-site defense). Localhost, the tailnet address and
  bound addresses are always allowed; you only need this for a
  hostname or a reverse proxy.
- `smtp`: optional. When `host` is set, invitation and password-reset
  links are also emailed to their recipients (without it, admins pass
  the links on by hand). `tls` is `"starttls"` (default, port 587),
  `"tls"` (implicit TLS, port 465) or `"none"` (port 25); `port`
  overrides the default for the mode; `username`/`password`
  authenticate with PLAIN when set; `from` is the sender address. Test
  with `iar remote test-email you@example.com`. A config file holding
  the password should be readable only by you (`chmod 600`).

### acestep

Settings in this section are read when the engine daemon starts. The
radio stops and restarts the daemon around every batch, so an edit here
is picked up within a cycle on its own.

- `port`: pins the engine API to a fixed localhost port. The default 0
  allocates a free port for each engine daemon (the port is recorded in
  the state directory and shown by `iar engine status`).
- `idle_minutes`: the shared engine daemon shuts down after this long
  with nothing using it, freeing GPU memory. Restarting the player
  within the window reuses the warm engine instantly. The radio stops
  the daemon at the end of every generation cycle anyway, so this is only a backstop for one left running by an
  interrupted run.
- `lm_model_path`: pins the engine's internal planner language model
  (e.g. `"acestep-5Hz-lm-0.6B"` or `"acestep-5Hz-lm-1.7B"`). Empty lets
  the engine pick one that fits your GPU.
- `lm_backend`: `"auto"` (default) runs the planner LM in a
  memory-friendly way (PyTorch backend, released from GPU memory between
  generations) on GPUs under 16 GB, and leaves the engine's faster vLLM
  default on larger ones. `"vllm"` or `"pt"` force a backend. If you see
  CUDA out-of-memory errors because other applications share the GPU,
  `"pt"` is the safe choice.
- `inference_steps` (1-20): diffusion steps for the turbo model. The
  default 12 renders audibly more high-end detail than the model's
  quick-start 8; on a strong GPU the speed difference is negligible
  because planning and decoding dominate generation time. 20 adds a
  little more brightness.
- `thinking`: when true, the engine's planner LM sketches the track
  before synthesis, which improves musical coherence at some speed cost.
- `offload_dit` is no longer used: the music model is always streamed
  from disk and released between cycles, so it never sits on the
  graphics card between songs. The key can be deleted.
- `max_track_seconds`: a ceiling on track length, however the length
  was decided - derived from a written lyric sheet, or picked by the
  engine's planner for an instrumental or a song it wrote the words
  for. Every path produces natural song lengths, typically three to
  four minutes. Longer plans cost proportionally more video memory and
  generation time, so the ceiling trims the occasional runaway pick
  without shortening normal songs; picks under the ceiling pass
  through untouched. 0 removes the ceiling.
- `repo_url`, `tag`: which engine version `iar setup` installs. Change
  only if you know you want a different release.

### buffer

Phased generation, the way music is produced: every model gets
the graphics card in turn, and none of them ever fights another for
it. A cycle begins before the engine wakes, with the card still free:
the lyric helper writes the coming batch's words there and names and
describes each song from them in the same breath (the wordsmith phase).
The writer keeps the card until every planned song has its own words,
yielding early only to a steer or an export - and planning never
outruns it: a batch that empties the shelf pauses, renders what is
already planned, and hands the card back to the writer for the next
round. For the opener the phase writes a single song's words so the
first song is never kept waiting, and it skips entirely when the
engine was left warm. Then the engine wakes and plans the batch (planner
alone on the card, the audio model dropped entirely, the pre-written
words consumed as-is), renders it from the planned audio codes (audio
model alone, streamed from disk), stores the songs on disk under the
data directory, and shuts down completely - between cycles the engine
holds no video memory and no system memory at all. Every listener -
this machine's player and each phone - takes its songs from that store.

Batch sizes climb a ladder: one opener as fast as possible
(engine-invented words allowed), then a ten-song audition of songs with
the writer's own words straight after it, then batches of 20, 40 and
80 - the top. Every rung is made whole; a batch is never cut down to
the room left in the store. While the ladder climbs it climbs on the
clock: after a rung is made, the generator waits as long as that
rung's music runs before making the next, less whatever listeners
skipped meanwhile (every device reports the seconds it skipped with
Next, and skipping is faster consumption), so a sound you may still
steer away from is never over-produced. Once the top rung has been
made, no clock runs at all. The store is stocked, and the engine
sleeps until the songs nobody has taken fall below the wake mark:
`reserve_songs` - enough for a fresh phone to fill its bank without
waking anything - plus `low_minutes` of music on top, so that once
the phone has filled up there is still that much left to play. Only
listeners taking songs bring the level down, so a phone paused on a
full bank wakes nothing, however long it sits, and a machine left
running with nobody listening makes nothing; two phones filling their
banks at once drain the store under the mark within minutes and wake
the engine at once. When it wakes it makes a whole batch of 80 and
sleeps again. With one listener taking a song every three or four
minutes, that is 80 songs made, then four to five hours asleep, then
80 more. A cycle renders everything it plans, and a batch under way
finishes even if the store crosses the mark part way through. A batch
cut short - the writer running out of words at 25 of 80, say - that
still leaves the store stocked counts as the top rung made, so the
next wake, hours later, makes a whole 80 rather than the rest of that
one; cut short with the store under the mark, the rest of the rung
follows within the minute, and plans the interrupted batch left
waiting for their audio count toward the rung rather than on top of
it. A steer drops every stored plan and song and restarts the ladder,
so trying prompts never wastes deep work - but a restart of the
player does not: the store carries a context, a build stamp and the
rung the ladder had reached, continues across restarts of the same
binary, and is cleared when a different build of the player takes
over, so songs rendered by older code never linger into an upgrade. A
radio that comes back to a stocked store sleeps until the store falls
under the mark and then makes a whole 80, as it would have without
the restart. `restart` empties the store and puts the ladder back on
its first rung without touching the session, and `iar buffer clear`
does the same to a stopped radio. The clearing on a new build has an
escape hatch for builds that change nothing about the songs - a fix to
the phone, say: with the radio stopped, `make keep-library` (or
`iar buffer keep`) stamps the store as made by the build you are about
to start, and that start adopts it, songs and all.

Playing a song does not delete it from the store. The player takes
it, which marks it as consumed and leaves it on disk for a player that
has not caught up - a phone that was away, say, plays the songs the
speakers already played before it takes anything new. The store keeps
the newest `songs` taken songs and trims the oldest beyond that; the
songs nobody has taken yet are what the generator fills against, and
they are never trimmed. A steer or `restart` drops the lot. At the
default settings the store holds up to about 172 untaken songs (a
batch of 80 made just under a wake mark of about 93) plus 72 taken
ones - about 245 songs, around 1.2 GB at the radio's usual song
sizes.

- `songs` (3 or more, 72 by default): how many taken songs the store
  keeps for players that have not caught up. The deepest phone setting
  holds 72, so the default lets a phone that comes back find
  everything it missed. Out-of-range values are clamped at load.
- `reserve_songs` (1 or more, 80 by default): untaken songs always
  kept in store, so a fresh phone can fill its bank without waking the
  engine. The deepest phone setting takes 72 at once.
- `low_minutes` (0 or more, 45 by default): how much music beyond the
  reserve the store keeps before the engine is woken. The wake mark
  is the reserve plus this many minutes' worth of songs at the mean
  length of what is in store; the engine sleeps while the untaken
  songs number the mark or more, and makes a whole top batch once
  they fall under it. 0 wakes it at the reserve exactly.
- `phased` is no longer used: whichever engine makes it, every song is
  planned, rendered and kept in the store. The key can be deleted.

### ollama

- `enabled`: when true and a daemon is reachable, the player asks Ollama
  to refine steering inputs into structured, validated updates to the
  sound, to enrich vague starting prompts, and to write lyrics for
  vocal tracks. All of it happens in the background and only shapes
  later tracks; the deterministic built-in path handles every input on
  its own, so when Ollama is off or unreachable everything still works.
- `url`: daemon address.
- `model`: the model that writes lyrics, names songs and reads your
  steering. A name here always wins. Empty lets the radio choose one
  from the installed models on its first start and keep it: it
  prefers `qwen3:4b-instruct`, then another Qwen3 4B or 8B instruct
  model, then any Qwen3 4B or 8B, and otherwise the largest chat
  model up to 8 GB as `ollama list` shows sizes (if every one is
  larger, the smallest of them); embedding, safety, code, vision and
  speech models are never chosen. The choice is kept in
  `state/writer-model` in the data directory, so a model installed
  later for something else never becomes the writer. `iar doctor`
  shows the model in use and where it came from. To change it, set a
  name here (case, and a leading `registry.ollama.ai/library/`, do not
  matter), or delete that file to let the radio choose again. A model named here or kept from before
  that is no longer installed is reported on the terminal (by
  `iar export` too), by `iar doctor` and in the log (event
  `writer_model_missing`), and songs are written with a fresh choice
  meanwhile; a kept one is replaced by it, a name set here is left as
  it is.
- `gpu_layers`: how much of the helper model may go onto the graphics
  card. The default 0 follows the music engine: while a generation
  cycle holds the card the helper stays entirely on the CPU - a helper
  load grabbing leftover memory mid-generation is exactly what pushes
  the card into out-of-memory - and the moment the music engine gives
  the card up for the writer's turn, the Ollama daemon places the
  model there, where lyric and naming calls take seconds instead of
  minutes. Set -1 to always
  let the daemon place the model (sensible on a machine with video
  memory to spare), or a positive number to always put that many
  layers on the card.

### sessions

- `auto_retention_days`: sessions that were never given a name (the
  `session-...`, `prompt-...` and `<preset>-...` ones saved
  automatically) are deleted this many days after they last played, at
  startup and every half hour while playing. The default, `0`, keeps
  them: they are the sounds you go back to when a change did not work
  out, so clearing them is a decision (`delete autos`) rather than a
  timer. Named sessions, presets and the playing session are never
  touched.

### Environment variables

- `IAR_DATA_DIR`: relocates all state (engine install, sessions, exports,
  logs). Defaults to `$XDG_DATA_HOME/iar` or `~/.local/share/iar`.
- `IAR_CONFIG_DIR`: relocates the config file. Defaults to
  `$XDG_CONFIG_HOME/iar` or `~/.config/iar`.

### Data layout

Inside the data directory:

- `engine/` - the music engine checkout, its Python environment and model
  checkpoints, about 20 GB. The engine renders each song to a file under
  `engine/.cache/`, which is removed once the song is in the store
- `sessions/` - one JSON file per saved session, plus `deleted-presets`
  (the list of presets hidden with `iar sessions delete`)
- `buffer/` - the song store: `plans/` (small JSON song plans),
  `tracks/` (rendered MP3s, each with a JSON metadata sidecar that also
  records when the song was taken), the stored steering context, and
  the player's cursor. The largest directory after `engine/`; how much
  it holds follows the batch ladder and the `buffer` settings - up to
  about 245 songs, around 1.2 GB, at the defaults
- `songbook.jsonl` - one line per song the radio has made: the file's
  hash, its name, words and prompt, the premise the words were written
  from, and where it was saved
- `premises.json` - the song premises written ahead and not yet used,
  kept per theme, with what the next ones must differ from (see
  [Lyrics](#lyrics)). Safe to delete while the radio is stopped: the
  premises are written again as songs need them. Only the radio writes
  it; `iar export` reads it and leaves it as it was
- `snippets/<tag>/` - tracks captured with the save command, one
  directory per tag (`untagged/` when none was given)
- `remote/` - the phone remote's accounts and login sessions
  (`users.json`, `sessions.json`; owner-only)
- `exports/` - MP3 exports
- `logs/iar.log` - structured JSON log of the player
- `logs/engine-daemon.log` - the shared engine daemon's log
- `logs/*.log.1`, `logs/*.log.2` - the two older copies of each log,
  kept when it reaches its size cap
- `state/` - engine daemon state, locks and phase-duration records

## Models and licensing

The code is MIT licensed. Model weights are never bundled: `iar setup`
downloads them from their publishers into the player's data directory,
with visible progress, and the default path needs no account, token or
license click-through.

**ACE-Step 1.5, the music engine.** The code lives at
[github.com/ace-step/ACE-Step-1.5](https://github.com/ace-step/ACE-Step-1.5)
(MIT, pinned to a release tag by `iar setup`); the weights at
[huggingface.co/ACE-Step/Ace-Step1.5](https://huggingface.co/ACE-Step/Ace-Step1.5)
(MIT, ungated, about 10 GB: the turbo diffusion model, a 1.7B planner
language model, a Qwen3 text embedder and the audio VAE). Setup also
fetches the smaller 0.6B planner from
[huggingface.co/ACE-Step/acestep-5Hz-lm-0.6B](https://huggingface.co/ACE-Step/acestep-5Hz-lm-0.6B)
(MIT, about 1.2 GB), which the engine uses automatically on cards with
less memory - the turbo model plus the 0.6B planner fit comfortably in
8 GB, and on cards under 16 GB the planner runs on the memory-friendly
PyTorch backend (see [the acestep section](#acestep)). Output is 48 kHz
stereo, full-song generations with optional sung vocals. The model card
states that music generated with ACE-Step 1.5 may be used commercially
(the training data is licensed, royalty-free, or synthetic); verify
current terms on the model card if this matters for your use.

The engine runs as a local API server, listening on localhost only,
managed by a daemon the player starts, supervises and restarts as
needed (`iar engine status` / `iar engine stop`). The daemon is
started for each generation cycle and shut down again afterwards, so between cycles it holds no
graphics memory and no system memory at all.

**The Ollama model, the radio's other voice.** The steering interpreter
and the lyric writer run on a model your
[Ollama](https://ollama.com) daemon has installed - the one set in
`ollama.model`, or the one the radio chose and kept (see
[ollama](#ollama)); a small, fast instruction-following model is
plenty. The player never downloads
Ollama models, and whichever one you point it at keeps its own license
terms, which also apply to the lyrics it writes.

**Language identification.** The check that a song asked for in
another language did not come back in English uses
[whatlanggo](https://github.com/abadojack/whatlanggo) (MIT), whose
letter-trigram profiles of 84 languages are compiled into the binary.

**Embedded word data.** The lyric writer embeds two small datasets in
the binary, used to check syllable counts, rhymes and vocabulary
offline: the [CMU Pronouncing
Dictionary](https://github.com/cmusphinx/cmudict) (Carnegie Mellon
University, BSD-style license; the notice ships as
`LICENSE.third-party` in binary releases and lives at
`internal/prosody/data/LICENSE` in the source tree), and an English
word-frequency list from Peter Norvig's [Natural Language Corpus
Data](https://norvig.com/ngrams/), derived from the Google Web Trillion
Word Corpus. The names, places and abbreviations in that list, which
are never offered as rhyme words, were told from everyday words with
the [SCOWL](http://wordlist.sourceforge.net/) word lists (Kevin
Atkinson; the notice is in the same file).

## Troubleshooting

`iar doctor` checks system tools, the GPU, the engine install and
whether the engine is responding, and prints the path to the structured
log, which has the full story including the engine's own output.

- **"music engine not installed"** - run `./iar setup`.
- **No sound** - confirm `pw-play` or `pacat` plays something, then try
  `./iar --player pipe`.
- **The first track takes a while** - the initial model load is a few
  minutes; later launches skip it while the store holds songs.
- **Buzz or static while a track generates** - if the underrun counter
  (in the header and in `iar doctor`) stays at zero, the audio sent to
  the speakers is clean and the noise is electrical interference induced
  after the digital output.
- **Generation failures** - playback degrades gracefully (the store,
  then looping the last track, then silence) and the engine restarts
  itself; expect at most a couple of minutes of looped music.
  The interface and `iar doctor` show the failure streak and the last
  reason.
- **What did the car just do?** - the phone notes each command the car
  or the system sends - a button, or a seek with the spot it asked for
  and what the radio made of it - in the structured log
  (`logs/iar.log`); look for the lines whose event is `remote_note`.
- **Songs in the wrong language** - lyrics asked for in a language
  other than English are checked as they are written. A sheet that
  comes back in English is asked for again, at most twice, with the
  language spelled out; one still in English is dropped and never
  sung. A sheet is read by a language identifier with all 84 of its
  languages competing (see [Models and licensing](#models-and-licensing)):
  it is English when the identifier reads the sheet as a whole as
  English, or reads two in five of its lines as English one by one.
  Each distinct line counts once, so a chorus with an English line or
  two is no mark against it however often it comes round, and a sheet
  of fewer than 12 sung words is not judged at all. A song's name is
  checked word by word, and an English one is replaced by a name from
  the song's own first line.

  When the writer keeps answering in English, the songs wait for it:
  past the first song after a change, no song is made from words the
  music engine invents. The header shows a red
  `[wrong language: 5 dropped]` flag (`[wrong language: 5]` on a
  terminal too narrow for the whole line), and `status` prints the
  same, counting the sheets dropped since the last one that came back
  in the song's language; it clears when one does, or when the
  session's languages change. After a round of writing in which every
  sheet came back in English, the writer is left alone for a minute
  before it is asked again, then two, four, eight, and at most 15
  minutes; the first sheet in the song's language ends the pause, and
  so does a switch of language. A steer, a switch of language and an
  export are never held up by it: the writer is asked for the first
  song after a steer or a switch straight away. The log records each
  dropped sheet with the language, the model and what the identifier
  made of it (event `lyrics_wrong_language`), one
  `lyrics_wrong_language_batch` line per round, and a
  `lyrics_wrong_language_backoff` line whenever the pause changes.
  Many drops point at the model: `iar doctor` names the one in use,
  and `ollama.model` sets another.
- **Songs repeating a subject or a word** - each song is written from
  a premise of its own (see [Lyrics](#lyrics)), and `songbook.jsonl`
  keeps it in the song's `premise` field, so two songs that sound like
  the same song can be compared by what they were asked to be about. A
  `premise` holding a few words of the theme instead of a paragraph
  means no premise could be had for that song and it took one part of
  the theme: the log has one `premises_stocked` line per refill - a
  refill is one request of eight premises or several, so `count` can be
  more than eight - with how many premises were kept (`count`), how
  many were thrown away (`rejected`), the model and the seconds it
  took, and the reason when a request failed. A `count` of 0 time
  after time points at the model: `iar doctor` names the one in use,
  and `ollama.model` sets another. The first song of a session is the
  usual one to carry part of the theme: its premises are given twenty
  seconds. A `premise_set_aside` line names a premise that was dropped
  from the pool because two lyric sheets written from it were. To start
  a theme's premises over, stop the radio and delete `premises.json`
  from the data directory.

  One word in song after song is what the writer's memory of recent
  songs is for: it takes three songs sharing a word before the word
  counts as worn, and from then on the writer is told to plan and write
  the next song without it - at most six words at a time, the most
  worn first. A plan that leans on two worn words anyway is asked for
  once more (`scribe_brief_worn` in the log), and the second answer
  stands. A song written in one pass (any language other than English,
  or `smoothbrain`) that uses three of them is asked for once more as
  well: `lyrics_worn_retry` lists the words, and `lyrics_worn_kept`
  says which of the two sheets was sung and how many worn words each
  held. The memory holds the last 20 sheets, so a word can still turn
  up in several of a session's first songs before it is noticed, and a
  small model writing a language it knows few words of will keep
  coming back to the ones it has.
  A chorus of one word shouted over and over is trimmed: the log has a
  `lyrics_repeats_trimmed` line for each sheet that had repeats cut,
  with the words and lines removed and the longest run found, and a
  `lyrics_repeats_dropped` line for each sheet that was nothing but
  the repeat twice running and was never sung.
- **A line ends on a word that makes little sense** - `scribe` holds
  pairs of lines to rhyme, and a small model sometimes reaches for a
  word that rhymes over one that fits what the line is saying. The
  words it is offered for a rhyme are everyday ones, never names or
  abbreviations. `lyrics smoothbrain` writes without the rhyme rules,
  and `ollama.model` sets another model.
- **Where did the older log lines go?** - each log is capped
  (`log_max_mb`, `engine_log_max_mb`); at its cap it moves to
  `logs/<name>.log.1`, the one before that to `.log.2`, so the two
  previous files sit next to the current one in `logs/`.

Known limitations: this is a background-music radio, not a songwriting
studio - you steer the vibe, the machine makes the calls - and the
phone remote has no self-service password reset; an admin hands out
reset links.

## Development

```sh
make help          # list targets
make test          # unit tests (silent; no audio devices touched)
make lint          # go vet + gofmt check
make smoke         # end-to-end test of the built binary (sandboxed, silent)
make browser-test  # the phone remote in headless Firefox
make screenshots   # re-shoot the screenshots above
make release       # build the release tarballs and checksums into dist/
```

The test suite, smoke test and browser test never make a sound: they use
the null or file audio backends, sandboxed data directories, and a
temporary null audio sink for the browser. See
[CONTRIBUTING.md](CONTRIBUTING.md) to get started.

## License

MIT - see [LICENSE](LICENSE). The pronouncing dictionary embedded in the
binary carries its own BSD-style notice; see
[Models and licensing](#models-and-licensing).
