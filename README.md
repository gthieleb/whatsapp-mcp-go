# WhatsApp‑MCP (Go Edition)

A lightweight, WhatsApp MCP server and bridge — rewritten entirely in Go for simplicity, portability, and real‑world automation workflows.

This project is a re‑imagining of the original **[whatsapp-mcp](https://github.com/lharries/whatsapp-mcp)** by **lharries**, who created the first WhatsApp MCP bridge using a Python MCP server and a Go WhatsApp client powered by **WhatsMeow**. Their work demonstrated how Claude Desktop could interact with WhatsApp through the MCP protocol, and this project would not exist without that foundation.

Start `whatsapp-bridge` -> then run `whatsapp-mcp-server` in your preferred mode (STDIO or HTTP).

<table>
  <tr>
    <td align="center">
      <img src="./screenshots/connector_claude.png" width="320" />
    </td>
    <td align="center">
      <img src="./screenshots/chat_example.png" width="320" />
    </td>
  </tr>
  <tr>
    <td align="center">
      <img src="./screenshots/n8n_demo.png" width="320" />
    </td>
    <td></td>
  </tr>
</table>

## Installation

### Prerequisites

- Go
- Anthropic Claude Desktop app (or Cursor) or `n8n` workflow
- FFmpeg (_optional_) - Only needed for audio messages. If you want to send audio files as playable WhatsApp voice messages, they must be in `.ogg` Opus format. With FFmpeg installed, the MCP server will automatically convert non-Opus audio files. Without FFmpeg, you can still send raw audio files using the `send_file` tool.

### Steps
1. **Clone this repository**

   ```bash
   git clone https://github.com/iamatulsingh/whatsapp-mcp-go.git
   cd whatsapp-mcp-go
   ```

2. **Run the WhatsApp bridge**
   Navigate to the whatsapp-bridge directory and run the Go application:

   ```bash
   cd whatsapp-bridge
   go run main.go
   ```

   The first time you run it, you will be prompted to scan a QR code. Scan the QR code with your WhatsApp mobile app to authenticate.
   After approximately 20 days, you will might need to re-authenticate.

   3. **Connect to the MCP server**
       ```bash
       cd whatsapp-mcp-server
       go build -o whatsapp-mcp
       ```
      Copy the below json with the appropriate {{PROJECT_BASE_PATH}} value:
      ```json
      {
           "mcpServers": {
               "whatsapp-mcp": {
                  "command": "{{PROJECT_BASE_PATH}}/whatsapp-mcp-server/whatsapp-mcp",
                  "env": {
                       "WHATSAPP_API_KEY": "c3VwZXItbG9uZy1yYW5kb20tc3RyaW5nLW1pbmltdW0tb2YtNjQtY2hhcmFjdGVycy15b3UtbmVlZC10by1wYXN0ZS1oZXJl"
                  }
               }
           },
           "preferences": {
               "sidebarMode": "chat",
               "coworkScheduledTasksEnabled": false
           }
       }
      ```

      > **Read-only by default.** The bridge refuses sends and the MCP server hides the
      > send tools unless `READ_ONLY=false`. The bridge and MCP server are separate
      > processes, so to enable sending you must set `READ_ONLY=false` in **both**: in the
      > bridge's environment (e.g. `whatsapp-bridge/.env` or `READ_ONLY=false go run main.go`)
      > and in the `env` block above (`"READ_ONLY": "false"`). Setting it in only one leaves
      > sending disabled: either the tools stay hidden, or `/api/send` returns 403.

      For **Claude**, save this as `claude_desktop_config.json` in your Claude Desktop configuration directory at:

      ```
      ~/Library/Application Support/Claude/claude_desktop_config.json
      ```

      For **Cursor**, save this as `mcp.json` in your Cursor configuration directory at:

      ```
      ~/.cursor/mcp.json
      ```

### Windows Compatibility

If you're running this project on Windows, be aware that `go-sqlite3` requires **CGO to be enabled** in order to compile and work properly. By default, **CGO is disabled on Windows**, so you need to explicitly enable it and have a C compiler installed.

#### Steps to get it working:

1. **Install a C compiler**  
   We recommend using [MSYS2](https://www.msys2.org/) to install a C compiler for Windows. After installing MSYS2, make sure to add the `ucrt64\bin` folder to your `PATH`.  
   → A step-by-step guide is available [here](https://code.visualstudio.com/docs/cpp/config-mingw).

2. **Enable CGO and run the app**

   ```bash
   cd whatsapp-bridge
   go env -w CGO_ENABLED=1
   go run main.go # or use this to enabled webhook and http streaming, `WEBHOOK_URL=http://192.168.178.119:5777/sse IS_HTTP=true go run main.go`
   ```

### Or run everything in Docker

The repo ships a `docker-compose.yaml` at the root that brings up three
services: `postgres`, `wa-bridge`, and `wa-mcp`. The MCP server is
started in **HTTP mode** (port 5777) because that is the only mode that
fits a long-running container — see "MCP server: stdio vs HTTP" below
for when to use each.

```bash
# 1. Set the four required vars (in .env at repo root, or in your shell)
cat > .env <<EOF
WHATSAPP_API_KEY=$(openssl rand -base64 48)
WHATSAPP_JWT_SECRET=$(openssl rand -base64 48)
POSTGRES_USER=whatsapp
POSTGRES_PASS=$(openssl rand -base64 24)
EOF

# 2. Bring it all up
docker compose up
```

Once running:
- Bridge REST API: `http://localhost:8080/api/...` (after `/auth/login`)
- MCP HTTP endpoint: `http://localhost:5777`

### MCP server: stdio vs HTTP

The MCP server has two run modes selected by `IS_HTTP`:

| Mode | When to use | How to launch |
| --- | --- | --- |
| **stdio** (`IS_HTTP=false`, default) | Claude Desktop, Cursor, or any host that spawns the MCP server as a child process | `go build` a local binary; reference it from `claude_desktop_config.json` / `mcp.json` (see below) |
| **HTTP** (`IS_HTTP=true`) | n8n, web automation, or any client connecting over the network | `docker compose up` — the `wa-mcp` service runs in HTTP mode by default, listening on `:5777` |

Stdio mode is **not** appropriate for the Docker image — Claude Desktop
does not natively `docker run` to spawn an MCP child. Build a local
binary instead.

## Authentication

The HTTP API is protected by a two-step **API key → JWT** flow.

1. Send your static API key to `/auth/login` once. The bridge returns a 45-minute JWT.
2. Use the JWT as `Authorization: Bearer <jwt>` on every `/api/...` call.

### Step 1: Get a JWT

```bash
curl -X POST \
  -H "Authorization: Bearer $WHATSAPP_API_KEY" \
  http://localhost:8080/auth/login
# {"token":"eyJhbGciOiJIUzI1NiIs..."}
```

### Step 2: Call the API

```bash
TOKEN=eyJhbGciOiJIUzI1NiIs...
curl -H "Authorization: Bearer $TOKEN" http://localhost:8080/api/chats
```

The MCP server does this automatically: configure `WHATSAPP_API_KEY` and it
fetches/refreshes JWTs as needed.

### Rate limiting

`/auth/login` is rate-limited per client IP (default: 5 attempts / minute).
Override with `AUTH_LOGIN_RATE=<count>/<window>` (e.g. `10/30s`). Behind a
reverse proxy, terminate rate limiting upstream — the bridge currently uses
`r.RemoteAddr` and does not consult `X-Forwarded-For`.

### Webhook delivery

With `WEBHOOK_URL` set, the bridge posts one JSON body for every incoming
message that has text or media. An empty `WEBHOOK_URL` disables the webhook and
no request is made.

| Field | Type | Meaning |
| --- | --- | --- |
| `chat_jid` | string | Chat or group the message belongs to (`...@s.whatsapp.net` or `...@g.us`) |
| `sender` | string | Sender's phone-number part |
| `content` | string | Text content, empty for media-only messages |
| `is_from_me` | bool | Whether the linked account sent the message |
| `timestamp` | string | Message time as RFC 3339 in UTC with sub-second precision |
| `push_name` | string | Sender's push name |
| `is_group` | bool | Whether the chat is a group (`@g.us`) |
| `message_id` | string | WhatsApp message id |
| `media_type` | string | `image`, `video`, `audio`, `document`, or empty for text |
| `filename` | string | Stored media filename, empty for text |

`timestamp` is written as RFC 3339 in UTC with sub-second precision, for example
`2026-12-18T21:34:48.603Z`. A receiver can therefore decode it straight into a
time value instead of parsing Go's default time rendering. A source time in a
non-UTC location is converted, so the same instant always arrives in UTC.

```json
{
  "chat_jid": "120363021800000001@g.us",
  "sender": "491700000002",
  "content": "hello",
  "is_from_me": false,
  "timestamp": "2026-12-18T21:34:48.603Z",
  "push_name": "Gunnar",
  "is_group": true,
  "message_id": "ABCDEF123456",
  "media_type": "",
  "filename": ""
}
```

**Delivery failures are visible.** The bridge inspects the response status. Any
status outside 2xx and every transport error logs a warning naming the status
code and the message id, and increments a consecutive failure count. A
successful post resets that count to zero. `GET /api/auth/status` exposes the
count as `webhook_failures`:

```json
{
  "connected": true,
  "logged_in": true,
  "pairing_required": false,
  "qr_stale": false,
  "wa_version": "2.3000.1030000000",
  "webhook_failures": 0
}
```

The bridge does not retry a failed post: the consumer's poll covers that gap,
and a retry loop here would need its own bounds.

### Group and profile endpoints

The bridge exposes WhatsApp group work and the profile "about" text under
`/api/...`. Every call needs the bearer token from `/auth/login`.

#### Read a group

```bash
curl -H "Authorization: Bearer $TOKEN" \
  http://localhost:8080/api/groups/120363021800000001@g.us
```

```json
{
  "success": true,
  "message": "Group info",
  "jid": "120363021800000001@g.us",
  "name": "Familie",
  "description": "Weekly sync",
  "announce": true,
  "locked": true,
  "join_approval": false,
  "ephemeral": 86400,
  "participants": [
    {
      "jid": "491700000001@s.whatsapp.net",
      "phone_number": "491700000001",
      "role": "superadmin",
      "is_self": true
    },
    {
      "jid": "491700000002@s.whatsapp.net",
      "phone_number": "491700000002",
      "role": "member",
      "is_self": false
    }
  ]
}
```

`description` is the group's WhatsApp topic. `ephemeral` is the disappearing
messages timer in seconds (`0` when off). `role` is `superadmin`, `admin` or
`member`; `is_self` marks the linked account. `phone_number` is omitted when
WhatsApp does not disclose it. An unknown group answers `404`, a WhatsApp-side
failure `502`, both as JSON with `success: false`.

#### Create a group

```bash
curl -X POST -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"name":"Projekt","participants":["491700000002","491700000003@s.whatsapp.net"]}' \
  http://localhost:8080/api/groups
# {"success":true,"message":"Group created","jid":"120363021800000099@g.us"}
```

`name` is required and limited to 25 characters. `participants` must not be
empty; each entry is an international phone number (a leading `+` is accepted)
or a user JID. A missing name, a name longer than 25 characters, an empty
participant list or an unresolvable participant answers `400` before WhatsApp is
contacted.

When WhatsApp refuses a participant while creating the group, the answer is
`502` and names the participant; `success` stays `false` even though the group
exists:

```json
{
  "success": false,
  "message": "WhatsApp refused participant 491700000002@s.whatsapp.net; the group 120363021800000099@g.us was created without them",
  "jid": "120363021800000099@g.us",
  "failed_participants": [{"jid": "491700000002@s.whatsapp.net", "error": 403}]
}
```

#### Update a group

```bash
curl -X PUT -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"name":"Projekt 2027","announce":true,"ephemeral":"7d"}' \
  http://localhost:8080/api/groups/120363021800000001@g.us
# {"success":true,"message":"3 of 3 fields applied","applied":["name","announce","ephemeral"],"failed":[]}
```

Only the fields present in the body are changed, from `name`, `description`,
`announce`, `locked`, `join_approval` and `ephemeral` (`off`, `24h`, `7d`,
`90d`). An unknown field, an invalid `ephemeral` value, an empty name, a name
over 25 characters and an empty body answer `400` before any change is sent.

Fields are applied one after another. `applied` lists what changed, `failed`
names each refused field with its reason, and `success` is true only when every
requested field was applied. The status is `200` when at least one field
changed; when none did, it is the mapped error status (`403` for a missing
permission, `404` for an unknown group, `502` for a WhatsApp-side failure):

```json
{
  "success": false,
  "message": "1 of 2 fields applied",
  "applied": ["name"],
  "failed": [{"field": "description", "reason": "info query returned status 403: forbidden"}]
}
```

The description is written through the topic call with a fresh topic id, so the
bridge always reads the current topic first.

#### Set the profile about text

```bash
curl -X PUT -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"about":"Available 9 to 17"}' \
  http://localhost:8080/api/profile/about
# {"success":true,"message":"Profile about text updated","about":"Available 9 to 17"}
```

An empty text answers `400`. The response returns the text the bridge handed to
WhatsApp.

#### Safety: read-only switch and write budget

The two group writes and the profile write answer `403` with a JSON error when
`READ_ONLY` is enabled and do not contact WhatsApp. Reads stay available.

All three write endpoints share one budget of **10 writes per minute** with a
burst of 2. Override the rate with `WRITE_BUDGET_PER_MIN=<count>`; an unset or
invalid value falls back to 10. Above the budget a call answers `429` with a
`Retry-After` header in whole seconds and may be retried after that delay.
`/api/send` keeps its own behaviour and is not part of this budget.

## Architecture Overview

This application consists of two main components:

1. **WhatsApp Bridge** (`whatsapp-bridge/`): A Go application that connects to WhatsApp's web API, handles authentication via QR code, and stores message history in SQLite. It serves as the bridge between WhatsApp and the MCP server.

2. **MCP Server** (`whatsapp-mcp-server/`): A Go implemention of the Model Context Protocol (MCP), which provides standardized tools for Claude to interact with WhatsApp data and send/receive messages.

### Data Storage

- All message history is stored in `postgres` by default and you'll need to create a database name `whatsapp` OR a SQLite database within the `whatsapp-bridge/store/` directory
- The database maintains tables for chats and messages
- Messages are indexed for efficient searching and retrieval

### MCP Tools

Claude can access the following tools to interact with WhatsApp:

- **search_contacts**: Search for contacts by name or phone number
- **list_messages**: Retrieve messages with optional filters and context
- **list_chats**: List available chats with metadata
- **get_chat**: Get information about a specific chat
- **get_group**: Get a group's name, description, `announce` and `locked` settings, join approval, disappearing-message timer in seconds and its participants with JID, phone number, role and self flag. Available in read-only mode.
- **get_direct_chat_by_contact**: Find a direct chat with a specific contact
- **get_contact_chats**: List all chats involving a specific contact
- **get_last_interaction**: Get the most recent message with a contact
- **get_message_context**: Retrieve context around a specific message
- **download_media**: Download media from a WhatsApp message and get the local file path
- **get_login_status**: Check whether the bridge is connected and logged in to WhatsApp. Returns `{connected, logged_in, pairing_required}`.
- **get_pairing_qr**: Fetch the WhatsApp pairing QR as a PNG image. Returns image content when pairing is required, or a text message when the bridge is already logged in. Useful for completing the initial device-link flow from inside an MCP-aware UI instead of from the terminal.

Send tools, available only when `READ_ONLY=false` is set for **both** the bridge and the MCP server (see step 3 above):

- **send_message**: Send a WhatsApp message to a specified phone number or group JID
- **send_file**: Send a file (image, video, raw audio, document) to a specified recipient
- **send_audio_message**: Send an audio file as a WhatsApp voice message (requires the file to be an .ogg opus file or ffmpeg must be installed)
- **create_group**: Create a group from a name and a non-empty list of participants as JIDs or international phone numbers, and return the new group JID
- **update_group**: Change a group's name, description, announce, locked, join approval or disappearing-message timer (`off`, `24h`, `7d`, `90d`), and report per-field success
- **set_profile_about**: Set the profile about text

### Media Handling Features

The MCP server supports both sending and receiving various media types:

#### Media Sending

You can send various media types to your WhatsApp contacts:

- **Images, Videos, Documents**: Use the `send_file` tool to share any supported media type.
- **Voice Messages**: Use the `send_audio_message` tool to send audio files as playable WhatsApp voice messages.
  - For optimal compatibility, audio files should be in `.ogg` Opus format.
  - With FFmpeg installed, the system will automatically convert other audio formats (MP3, WAV, etc.) to the required format.
  - Without FFmpeg, you can still send raw audio files using the `send_file` tool, but they won't appear as playable voice messages.

#### Media Downloading

By default, just the metadata of the media is stored in the local database. The message will indicate that media was sent. To access this media you need to use the download_media tool which takes the `message_id` and `chat_jid` (which are shown when printing messages containing the meda), this downloads the media and then returns the file path which can be then opened or passed to another tool.


## Technical Details

1. Claude sends requests to the MCP server
2. The MCP server queries the Go bridge for WhatsApp data or directly to the SQLite database
3. The Bridge accesses the WhatsApp API and keeps the SQLite or Postgres database up to date
4. Data flows back through the chain to Claude
5. When sending messages, the request flows from Claude through the MCP server to the bridge and to WhatsApp

### Authentication Issues

- **QR Code Not Displaying**: If the QR code doesn't appear, try restarting the authentication script. If issues persist, check if your terminal supports displaying QR codes.
- **WhatsApp Already Logged In**: If your session is already active, the Go bridge will automatically reconnect without showing a QR code.
- **Device Limit Reached**: WhatsApp limits the number of linked devices. If you reach this limit, you'll need to remove an existing device from WhatsApp on your phone (Settings > Linked Devices).
- **No Messages Loading**: After initial authentication, it can take several minutes for your message history to load, especially if you have many chats.
- **WhatsApp Out of Sync**: If your WhatsApp messages get out of sync with the bridge, delete both database files (`whatsapp-bridge/store/messages.db` and `whatsapp-bridge/store/whatsapp.db`) and restart the bridge to re-authenticate.

This fork takes the core idea and rebuilds it with a different philosophy:  
**one language, one binary, clean architecture, and flexible deployment.**

---

## Why This Project Exists

The original project is excellent, but it was designed specifically for **Claude Desktop**, and its architecture had a few constraints that made extending or deploying it more difficult. This fork was created to solve those pain points.

* ***Single Language: Everything in Go**
The original design split responsibilities: This dramatically simplifies development and distribution.

* **Clean Architecture: No Mixed Database Logic** 
Moving all database logic into the bridge

* **SQLite or PostgreSQL — Your Choice**
The original project only supported SQLite.

* **Two Communication Modes: STDIO + HTTP** The original project was built only for Claude Desktop (STDIO MCP). This makes the project usable far beyond Claude Desktop.

* **Docker Support** This makes deployment trivial on:
- servers  
- containers  
- orchestrators  
- local development  

---

## Features

- Full WhatsApp client using **WhatsMeow**
- Pure Go MCP server
- Clean API boundary between MCP and bridge
- SQLite or PostgreSQL support
- STDIO + HTTP modes
- Lightweight Docker image
- Easy deployment with Docker Compose
- No Python dependencies
- No mixed database logic
- Production‑ready architecture

---

## Credits

This project stands on the shoulders of two major contributors:

### **Original Author: lharries**
The initial idea, architecture, and implementation of WhatsApp‑MCP came from  
**https://github.com/lharries/whatsapp-mcp**

Their work demonstrated how MCP could be used to bridge WhatsApp and Claude Desktop.  
This fork would not exist without their project.

### **WhatsMeow**
The WhatsApp client functionality is powered by the incredible Go library:  
**https://github.com/tulir/whatsmeow**

Without WhatsMeow, none of this would be possible.

---

## Why You Might Use This Fork

Choose this version if you want:

- a cleaner architecture  
- a single‑language codebase  
- a portable binary  
- Docker support  
- PostgreSQL support  
- HTTP support for automation workflows  
- a more maintainable and extensible project  

The goal is not to replace the original project but to offer an alternative that fits different needs — especially for developers who prefer Go or want to deploy MCP‑based WhatsApp automation in production environments.
