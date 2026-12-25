# Faircopy: a self-hosted Plaud alternative in Go

**Turn finished recordings into transcripts and structured notes, on your own server.** Faircopy is an open-source counterpart of the Plaud app for people who record interviews, lectures, sales calls and site visits. Upload a recording or make one in the browser, correct the words while you listen, and collect them under the headings of a template. Every line of a note leads back to the second where it was said.

One Go binary, one SQLite database and a folder with sound files. No ffmpeg, no Python, no separate search server.

![A recording with its waveform, transcript, marks and notes](docs/screenshots/recording.jpg)

## From the sound to the document

**Listen and correct.** The word being spoken is lit in the transcript. Click a word to hear it again, change the speed, skip silence, set marks, split and join lines, and rename a speaker everywhere at once.

**Collect under headings.** A template lists headings with cue words. Without a language model, Faircopy quotes the sentences that fit. With one, the model writes short statements, and each must name a line of the transcript. Statements without a valid place are left out and counted.

![A structured note whose lines carry their time in the recording](docs/screenshots/note.jpg)

**See it as a map.** The same note, drawn from its headings. Click a line to hear it, or download the drawing as SVG.

![A map of the note](docs/screenshots/map.jpg)

**Record in the browser.** Parts are sent every few seconds, so a crash costs little. A red bar shows that recording is on, and a full-screen sign tells everybody in the room. Recording starts only after you have said how the people agreed.

![Recording in the browser, with the red bar and a mark](docs/screenshots/recorder.jpg)

**Share with an end date.** A link shows a note, the transcript, the sound, or any mix of them, until its last day or until you withdraw it.

![A shared page for people outside](docs/screenshots/shared.jpg)

![The library with folders and tags](docs/screenshots/library.jpg)

## Features

| Area | What you can do |
| --- | --- |
| Library | Folders, tags, occasions, places, title search, recordings shared by colleagues |
| Upload | WAV, MP3, M4A, Ogg (Opus, Vorbis) and WebM up to 1 GB and 24 hours, in parts, continued after a broken connection |
| Recorder | Pause, marks with labels, level display, visible sign, consent required before the start |
| Player | Waveform coloured by speaker, word light, speed, skipped silence, keyboard control |
| Transcript | Automatic, typed along with the sound, or imported from SRT, WebVTT and text. Export to all three |
| Speech service | Any OpenAI-compatible `/audio/transcriptions` address. Long recordings are cut at quiet places, and only failed pieces are repeated |
| Word list | Names and terms go to the speech service as a hint and repair wrong spellings afterwards |
| Notes | Templates for interview, lecture, sales call, site visit and meeting, own templates, Markdown export, printing, map |
| Health conversations | An empty form that is only filled in by hand. Faircopy gives no medical advice |
| Search | Transcripts, marks, notes and titles, limited to what you may open |
| Keeping | Delete the sound or everything after a number of days, exemptions, an own end date for each recording |
| API | Uploads, sound with ranges, transcripts, notes and search |

### What works without a speech service or a model

Player, marks, typed and imported transcripts, notes by rules, map, search, exports and links. The app says plainly when automatic transcripts are not available.

## Recording other people

**Laws differ by country and state.** In some places everybody has to agree before you record, and recording in secret can be a crime. Faircopy asks how the people agreed and keeps the answer with the recording. It cannot check it, and it gives no legal advice.

## Privacy

- A new recording is visible to its owner alone. Managers, workspace owners and platform administrators have no page that shows it. Whoever runs the server can still reach its disk.
- The permission is checked on every request, also for each range of the sound.
- Files are checked by their content in Go code. No outside program ever touches an uploaded file.
- Deleting a recording removes the sound, waveform, transcript, marks, notes, links, search entries and notifications. Deleted text is overwritten in the database, and the write-ahead log is emptied. Your backups are yours to clean.
- Sound leaves the server only when somebody presses **Transcribe**, and it goes to the connected service alone.

## API example

```bash
curl -X POST http://127.0.0.1:8080/api/v1/uploads \
  -H "Authorization: Bearer $API_KEY" -H "Content-Type: application/json" \
  -d '{"name": "visit.mp3", "size": 5120000, "kind": "site visit", "consent": "asked and agreed"}'

curl "http://127.0.0.1:8080/api/v1/recordings/3/transcript?format=srt" \
  -H "Authorization: Bearer $API_KEY"
```

Every endpoint is described on the `/docs` page of your installation.


## Business features in every workspace

| Area | What is included |
| --- | --- |
| Public site | Home, features, pricing, about, FAQ, blog, contact, status, API docs, terms, privacy, sitemap |
| Accounts | Sign-up, sign-in, password reset, device list, rate limits |
| Teams | Several workspaces per user, email invitations, seat limits |
| Billing | Plans with enforced limits, invoices, manual payment approval, Stripe Checkout with signed webhooks |
| Support | Ticket threads between customers and staff |
| API | REST API, scoped keys (read-only or read and write), 120 requests a minute per key |
| Data | Search, filters and CSV export in every module |
| Administration | Users, workspaces, invoices, support desk, messages, blog, email log, audit log, settings |
| Live updates | Notifications over server-sent events |

## Roles

| Role | Access |
| --- | --- |
| Owner | Everything a manager can do, plus plan and payments |
| Manager | Team, API keys, speech service and model connection, rules for keeping, activity log. No access to private recordings |
| Editor | Record, upload, transcribe, correct, write notes, create links |
| Viewer | Open and export what was shared with them |
| Support (platform) | Users and workspaces (read), tickets, contact messages |
| Administrator (platform) | The whole installation |

## Quick start

You need Go 1.27 or newer, or Docker.

```bash
git clone https://github.com/imranbru99/plaud-ai-alternative-source-code.git
cd plaud-ai-alternative-source-code
go run . -demo
```

Open http://127.0.0.1:8080 and sign in with `owner@demo.test` and `demo-pass-2026`. The same password works for `admin@`, `support@`, `manager@`, `editor@` and `viewer@demo.test`. The `-demo` flag is for local testing only.

### Production

```bash
cp .env.example .env
# set BASE_URL, ADMIN_EMAIL and ADMIN_PASSWORD in .env
docker compose up -d --build
```

Put a reverse proxy with HTTPS in front of port 8080 and set `TRUST_PROXY=true` in `.env`, so that limits count each visitor and not the proxy. The proxy has to add the visitor's address to `X-Forwarded-For`, and port 8080 should be reachable only through it. Back up the `data` volume: it holds the database, the sound files and the encryption key. Browsers allow recording only over HTTPS or on localhost.

## Connecting a language model

Two connections are optional and separate.

**Speech service**, for automatic transcripts: any service with an OpenAI-compatible `/audio/transcriptions` address, for example OpenAI, Groq or a Whisper server of your own. Set `SPEECH_BASE_URL`, `SPEECH_API_KEY` and `SPEECH_MODEL` for the whole server, or connect one per workspace under **Speech service**. Word times are used when the service reports them. Otherwise they are estimated from the length of the words.

**Language model**, for notes written by a model: any OpenAI-compatible chat endpoint. Without it, notes are collected by rules.

Set it for the whole server with `LLM_BASE_URL`, `LLM_API_KEY` and `LLM_MODEL`, or per workspace under **Settings**. Keys are stored encrypted with AES-GCM.

To let workspaces use a model on a private address, set `ALLOW_PRIVATE_NETWORK=true`. It is off by default so that users cannot reach your internal network.

## Technology

- Go with the standard library HTTP server, router and templates
- SQLite in WAL mode through a pure Go driver, so there is no CGO and no separate database
- Server-rendered pages with a small amount of plain JavaScript, no front-end build step
- One binary with every template and asset embedded
- PBKDF2 password hashing, cross-origin request protection, content security policy, private-address blocking for outgoing requests

```
main.go              start-up and shutdown
internal/platform    accounts, roles, billing, support, administration, module engine
internal/agent       model client and network safety
internal/media       reads, checks and cuts sound files
internal/app         product modules
web                  templates, styles, scripts
```

Run the checks with `go vet ./... && go test ./...`.

## Known limits

- One server process per database. SQLite suits small and medium teams, not multi-server clusters.
- Paid plans last one month and are renewed by a new payment. There is no automatic card renewal.
- Rules find sentences by cue words. They do not understand a conversation, and the cue words of the starter templates are English.
- Telling speakers apart depends on the speech service. In a long recording it counts speakers anew in every piece, and you join them by renaming.
- The speech service was tested against a simulated server with the same interface, not against a paid provider.
- FLAC, AIFF and video files are not accepted.
- The Docker files are provided as a starting point and were not run in the release checks.
- Stripe and email need your own accounts and keys. Test them with your credentials before launch.
- The terms and privacy pages are templates and need legal review.

## License

[MIT](LICENSE)

## Notice

Faircopy is an independent project. It is not affiliated with or endorsed by Plaud, contains no Plaud code and does not connect to Plaud devices or accounts. Plaud is a trademark of its owner. The demo recordings are invented conversations read by computer voices.

## Contact

Built and maintained by **Imran Ahmed**. For custom development, installation, integrations or a tailored version of this project:

- Contact: https://imrandev.bd/contact
- Website: https://imrandev.bd
- GitHub: https://github.com/imranbru99
