# Proposal

## Why

Two gaps block the stack this bridge serves.

First, the outgoing webhook cannot be consumed. The payload writes `timestamp`
with Go's default `time.Time` rendering, for example
`2026-12-18 21:34:48.123 +0000 UTC`. The receiver decodes that field into a
`time.Time` and therefore expects RFC 3339, so every post fails with `400`
before the message is looked at. The bridge does not check the response status,
so the failure is silent: the log says "Webhook sent", the receiver records
nothing, and delivery depends entirely on the 30 second poll. This was observed
on 2026-12-18: the bridge logged a webhook for message
`491792999750@s.whatsapp.net`, the receiver stayed at zero ingests.

Second, group work is not possible. The bridge has no endpoint to create a
group, to read a group's description, or to change one, and the MCP server has
no tool for it. The profile "about" text cannot be set either. Everything the
WhatsApp library offers for this is unused.

## What Changes

- **Webhook timestamp**: `timestamp` is written as RFC 3339 in UTC with
  sub-second precision, so the receiver accepts it.
- **Webhook delivery is no longer silent**: the send path checks the response
  status, logs a warning that names the status code and message id on failure,
  and keeps a consecutive-failure count that `/auth/status` exposes as
  `webhook_failures`.
- **New read endpoint**: `GET /groups/{jid}` returns name, description
  (WhatsApp's group topic), member-only and admin-only settings, join approval,
  ephemeral timer and participants.
- **New write endpoints**: `POST /groups` creates a group, `PUT /groups/{jid}`
  sets name, description, `announce`, `locked`, `join_approval` and `ephemeral`,
  `PUT /profile/about` sets the profile text.
- **Read-only gating**: every new write endpoint answers `403` when
  `READ_ONLY` is enabled, exactly like `/send` does today.
- **Write pace**: write endpoints share a per-account budget and answer `429`
  with `Retry-After` instead of hammering WhatsApp, because group automation is
  the kind of traffic the platform penalises.
- **New MCP tools**: `get_group` (read, always registered) plus `create_group`,
  `update_group` and `set_profile_about` (write, registered only when
  `READ_ONLY` is off).
- **Tests**: unit tests for the timestamp format and the failure counter,
  handler tests against an injected WhatsApp client, and a contract test that
  parses the webhook body the way the receiver does.

Not included: WhatsApp Status posts (stories, `status@broadcast`), group
photos, profile photos, and community management. Status posts are not
supported by this change in either direction and need their own investigation.

## Capabilities

### New Capabilities

- `whatsapp-bridge-api`: the bridge's HTTP contract towards a consumer, meaning
  the shape and delivery behaviour of the outgoing webhook and the group and
  profile endpoints, including read-only gating and write pacing.
- `whatsapp-mcp`: the MCP tool surface this repository publishes, including
  which tools are read-only and which require write access.

### Modified Capabilities

None. This repository has no OpenSpec specs yet; both capabilities are new.

## Impact

- `whatsapp-bridge/main.go`: webhook payload and delivery check, new routes,
  read-only gating, write pace, `/auth/status` field.
- `whatsapp-bridge`: new group handlers and the client seam that lets the
  handlers be tested without WhatsApp.
- `whatsapp-mcp-server/helpers`: new tool inputs and handlers, registration
  gated by `IsReadOnly()`.
- Consumers: the `agent-event-bridge` receiver starts accepting posts once the
  timestamp is RFC 3339; no change is required there. The stack
  `agent-mvp-stack` needs a new image tag afterwards, which is a separate
  change in that repository.
- Documentation: `README.md` gains the new endpoints and tools.
