# Security

Please report problems privately to the owner of this repository, not in a
public issue.

The program is made for a public website that takes files from strangers. This
is what it assumes and what it does about it.

## Audio files are hostile

Decoders are large programs that parse complicated input, so ffmpeg is treated
as if it were already taken over.

- The web application never opens a recording. It checks the first bytes for a
  known type and hands the file on.
- ffmpeg gets one input file, one format chosen by us rather than detected, a
  short list of codecs, and no protocol but `file`.
- On Linux, ffmpeg runs in a sandbox of its own: Landlock limits it to reading
  that file and writing to one empty folder and blocks TCP connections;
  there are limits on memory, processor time, file size and open files; it gets
  no environment variables and can't gain privileges. `extractor-tractor doctor`
  says whether the system supports this. macOS and Windows have only the time
  limit, so use the containers there for files that you don't trust.
- Python sees only raw samples, never the original file.
- With `compose.yaml` or `compose.engine.yaml`, all of this happens in a container
  without internet access, accounts or root rights, and with a read-only file system.

## Models and Python packages are checked

- Weights are downloaded only by `setup`, over https, from fixed revisions, and
  must match size and SHA-256 in `internal/catalog`. The worker checks the hash
  again before each use.
- They are in the safetensors format. Pickle files, which can run code when
  opened, are not supported.
- Python packages are pinned by hash and installed ready-made, so that no build
  script runs. That includes PyTorch's builds for AMD and Intel, which come from
  its own server.
- GPU drivers keep the code that they compile for the chip in a folder that only
  the engine's user can open. The sandbox keeps ffmpeg out of it.

## The website

- Passwords are hashed with Argon2id. Sessions and invites are random and stored
  only as hashes. Cookies are `Secure`, `HttpOnly` and `SameSite=Strict`.
- Users can add a second step: a code from an authenticator app (TOTP) or a passkey
  (WebAuthn), which can't be used on a fake site. After the password there is no session
  yet, only a cookie that lasts five minutes and ten attempts. A code from an app works
  once. After 100 wrong ones since the last right one, the app is locked and only a
  recovery code or a passkey helps. The secrets of the apps are encrypted (AES-256-GCM)
  with the file `secrets.key` in the data folder. A recovery code can take the place of
  the second step, too.
- Recovery codes (80 random bits) and links to a new password (256 bits) work once and are
  stored only as hashes. Links in mails end after 30 minutes. Both set a new password
  and sign the user out everywhere, but don't skip the second step. **A recovery code,
  though, can do both, one after the other: whoever has two of them and the user name can
  open the account.** The page says so when it shows them.
- Asking for a link gets the same answer whether or not an account has the address. An
  address counts only after somebody opened the link that was sent to it. The secret in
  a link sits behind the `#`, so it doesn't reach proxies or logs.
- Every change to how somebody signs in needs their password again, and turning on the
  second step ends all other sessions. With a mail server, users hear about each change,
  and when somebody has the right password but keeps failing at the second step.
- The connection to the mail server is encrypted and its certificate checked, unless it is
  on the same machine or you turn that off.
- Requests that change something are refused when they come from another site.
- The content security policy allows scripts, styles and connections from the
  site itself only. The pages never build HTML from text.
- Someone else's song looks the same as one that doesn't exist.
- A link to a shared song holds a random 256-bit secret, of which only the hash
  is stored. The secret sits behind the `#`, so browsers don't send it when they
  open the page, but the page's own requests for the song have it in their
  address. This program never logs it; if you turn on access logs in your proxy,
  leave out addresses below `/api/shared/`. The link gives read access to that
  one song, by default only to people who are signed in, and ends when the owner
  stops sharing, makes a new link, deletes the song or is blocked. Anyone who may
  open a link can also pass it on.
- Admins are made only on the server's command line. For everybody else, their pages
  answer as if they didn't exist. They see names, numbers of songs, disk space and the day
  of the last visit. They can open a song only while there is a report about it, which
  takes somebody who had its link; a report stays open when the owner stops sharing.
  Making a link to a new password and deleting an account need the admin's own password.
  Admins can't do anything to each other, so a stolen session of one can't lock out the
  others. What they do is logged, and users are told when their song was removed, its link
  ended, or a link to a new password was made.
- **An admin can get into any account that has no second step**, by making a link to a new
  password and using it. The user is told, but only afterwards. Users who don't want to
  rely on that can turn on a second step, which admins can't remove on the website.
- Reports hold the reason, what the person wrote and, if they were signed in, their user
  name, but no address of their computer. They are deleted when an admin decides or the
  song goes. They are limited per address, per song and in total.
- Titles, setlists, settings, section names and corrected chords that a browser
  sends to be remembered are checked value by value, and only what was understood is
  stored. A setlist only takes songs of its own user.
  Links to a shared song show the corrected chords, but not the rest.
- The site may ask for the microphone, but not for the camera or anything else. It
  is on only while a user records or measures the delay. Recordings are kept in the
  user's own browser, where anyone who can use that browser could hear them; no part
  of the program sends them anywhere. Signing out deletes them.
- Sign-in, registration, uploads, storage, daily use and the queue are limited.
- https is required except on the same machine.
- Songs are deleted on schedule unless their user keeps them, which is limited to
  a number of songs per user, and at once when the user deletes them or their
  account. The original upload goes as soon as the song is separated.

## The practice coach

- It is off until the operator sets it up. Users can't choose where it connects.
- Song titles and questions come from users and could try to manipulate the
  model. It has no tools and no access to anything, so the worst result is a
  strange answer to the person who asked. Answers are shown as plain text.

## Guitar tracks for Music.AI

- It is off until the operator turns it on. After that, nothing is sent until a user
  starts it for one of their own songs. Only that song's guitar track goes out, without
  its title or the user's name.
- Every user brings a key of their own. The server encrypts it (AES-256-GCM) into a
  cookie, and keeps no copy: not in the database, in files or in logs. It holds the key
  in memory while it works for that user. The cookie is of no use to another account,
  can't be read by scripts, goes only to the addresses for this feature, and ends after
  30 days, on signing out or with *Forget my key*. The secret that opens the cookies is
  the file `cookie.key` in the data folder; deleting it and restarting makes all of them
  useless. Somebody with that file and a user's cookie can read that user's key.
- The program connects only to Music.AI and to the storage at Google that it uses, over
  https, and follows no redirects. The key is sent to Music.AI's API only.
- What comes back is treated like an upload: limited in size and opened only by the
  engine, in ffmpeg's cage.
- Attempts are limited per user and day, because each can cost that user money.

## Secrets

Tokens and API keys are read from files, not from options or environment
variables, where other programs could see them, and are never logged.

## Backups

- A backup holds everything the web application keeps, including `secrets.key` and
  `cookie.key`, and isn't encrypted. Whoever has it can read all songs and addresses, try
  out passwords against their hashes, and make the codes of the authenticator apps.
- Sessions and links to a new password are left out, so nobody is signed in with a backup,
  or signed in again by a restore.
- The program creates its files so that only the user it runs as can read them. If you
  redirect its output, that is up to your shell; see `umask` in the README.
- A backup that is restored may have been anywhere. Only the files that belong in one are
  accepted, under names that can't lead out of the folder, and links are refused. Checksums
  show whether it is damaged or cut off. They don't show who made it: somebody who can
  change the file can also change them, and add an account, for example. Restore only
  backups that were in safe hands.
- Restoring undoes what happened since: a password that was changed because somebody knew
  it counts again, and so do accounts that were blocked or deleted, and links that were
  ended. Repeat what mattered.

## What this doesn't cover

- With a GPU, the engine can reach the GPU's driver, which is part of the host's
  kernel. The compose files for GPUs open nothing else to the engine's container.
- Anyone with access to the server's files or to Docker can read the songs. They
  are not encrypted on disk.
- The engine's token gives full use of the engine. Create one per engine, and
  replace it by deleting the token file and restarting.
- With the engine on another machine, songs and the token travel between the two. The
  program insists on https unless you allow http, which is only safe inside a VPN.
  `compose.engine.yaml` lets nobody but the PC itself reach the engine until you say
  otherwise. The website trusts what the engine says about a song, within limits.
- The limits slow down a flood of requests but can't stop a large attack. Put a
  service for that in front if you expect one.
- Whoever can read a user's mail can set a new password, if that user added their
  address and has no second step.
- User names are not secret: registration has to say when one is taken.
