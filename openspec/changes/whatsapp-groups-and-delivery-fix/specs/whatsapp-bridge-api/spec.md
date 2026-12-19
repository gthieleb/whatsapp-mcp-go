# Spec Delta

## Purpose

The HTTP contract this bridge offers to a consumer: the outgoing webhook it
posts on every incoming message, and the group and profile endpoints that let a
consumer read and change WhatsApp group state. It fixes the wire format that a
receiver may rely on, how delivery failures become visible, and the safety
limits that keep automated group work from looking like abuse.

## ADDED Requirements

### Requirement: Webhook timestamp format

The outgoing webhook body SHALL carry `timestamp` as an RFC 3339 timestamp in
UTC with sub-second precision, so that a JSON decoder expecting `time.Time`
accepts it. The remaining fields SHALL stay as they are: `chat_jid`, `sender`,
`content`, `is_from_me`, `is_group`, `message_id`, `push_name`, `media_type`
and `filename`.

#### Scenario: Receiver decodes the body

- **WHEN** the bridge posts a message whose WhatsApp timestamp is
  `2026-12-18T21:34:48.603Z`
- **THEN** the body contains `"timestamp":"2026-12-18T21:34:48.603Z"`
- **AND** a receiver that decodes `timestamp` into a time value accepts the body

#### Scenario: Non-UTC source time

- **WHEN** a message timestamp is produced in a non-UTC location
- **THEN** the webhook carries the same instant expressed in UTC

### Requirement: Webhook delivery failures are visible

The webhook sender SHALL inspect the response status. On any status outside
2xx it SHALL log a warning naming the status code and the message id, and SHALL
count the failure. `/auth/status` SHALL expose the number of consecutive
webhook failures as `webhook_failures`, and a successful post SHALL reset that
count to zero.

#### Scenario: Receiver rejects the body

- **WHEN** the receiver answers `400`
- **THEN** the bridge logs a warning that contains the status code and the
  message id
- **AND** `/auth/status` reports `webhook_failures` greater than zero

#### Scenario: Recovery

- **WHEN** a later post is answered `200`
- **THEN** `/auth/status` reports `webhook_failures` as zero

#### Scenario: No webhook configured

- **WHEN** `WEBHOOK_URL` is empty
- **THEN** no request is made and the failure count stays unchanged

### Requirement: Group read endpoint

`GET /groups/{jid}` SHALL return the group's name, description, `announce`,
`locked`, `join_approval`, `ephemeral` seconds and its participants, each with
its JID, phone number when known, role and whether it is the account itself.
The description SHALL be the group's WhatsApp topic.

#### Scenario: Known group

- **WHEN** a caller requests a group the account is a member of
- **THEN** the response contains name, description, settings and participants

#### Scenario: Unknown group

- **WHEN** the requested JID is not a group the account belongs to
- **THEN** the response is `404` with a JSON error naming the JID

#### Scenario: WhatsApp unreachable

- **WHEN** the group lookup fails at the WhatsApp side
- **THEN** the response is `502` with a JSON error, never an empty group

### Requirement: Group creation

`POST /groups` SHALL create a group from a name and a non-empty list of
participants given as JIDs or international phone numbers, and SHALL return the
new group's JID. A missing or empty name, an empty participant list and a name
longer than WhatsApp's limit SHALL be rejected with `400` before WhatsApp is
contacted.

#### Scenario: Create a group

- **WHEN** a caller posts a name and two participants
- **THEN** the response is `200` with the new group JID
- **AND** the group is readable through `GET /groups/{jid}`

#### Scenario: Missing participants

- **WHEN** a caller posts a name and an empty participant list
- **THEN** the response is `400` and no group is created

#### Scenario: Participant without WhatsApp

- **WHEN** one participant number has no WhatsApp account
- **THEN** the response reports which participant failed and the group is not
  claimed as created

### Requirement: Group update

`PUT /groups/{jid}` SHALL apply only the fields present in the body, from
`name`, `description`, `announce`, `locked`, `join_approval` and `ephemeral`
(one of `off`, `24h`, `7d`, `90d`), and SHALL report per-field success. An
unknown field or an invalid `ephemeral` value SHALL be rejected with `400`
before any change is sent.

#### Scenario: Set the description only

- **WHEN** a caller puts `{"description":"Weekly sync"}` to a group the account
  administers
- **THEN** the description changes and every other setting keeps its value

#### Scenario: Not an administrator

- **WHEN** the account is a plain member and the caller changes the description
- **THEN** the response is `403` with a JSON error and the group is unchanged

#### Scenario: Partial failure is reported

- **WHEN** the body changes the name and the description and WhatsApp rejects
  the second change
- **THEN** the response reports the name as applied and the description as
  failed, and never reports overall success

### Requirement: Profile about text

`PUT /profile/about` SHALL set the profile "about" text and SHALL return the
text that WhatsApp accepted. An empty text SHALL be rejected with `400`.

#### Scenario: Set the about text

- **WHEN** a caller puts `{"about":"Available 9 to 17"}`
- **THEN** the response is `200` and the stored profile text equals the request

### Requirement: Writes respect the read-only switch

Every group and profile write endpoint SHALL answer `403` with a JSON error
when `READ_ONLY` is enabled, and SHALL NOT contact WhatsApp in that case. Read
endpoints SHALL stay available.

#### Scenario: Read-only bridge

- **WHEN** `READ_ONLY` is enabled and a caller posts a group
- **THEN** the response is `403` and no group is created
- **AND** `GET /groups/{jid}` still answers

### Requirement: Writes are paced

Write endpoints SHALL share a per-account budget. A caller above the budget
SHALL receive `429` with `Retry-After` in seconds and SHALL be able to retry
after that delay. Reads SHALL NOT be paced.

#### Scenario: Burst of group writes

- **WHEN** a caller sends more group writes inside the budget window than the
  budget allows
- **THEN** the excess calls answer `429` with `Retry-After`
- **AND** the delay is honoured: a call after the stated seconds succeeds

### Requirement: Consistent error bodies

Every new endpoint SHALL answer errors as JSON containing `success: false` and
a human-readable `message`, and SHALL use `400` for invalid input, `401` for a
missing or invalid token, `403` for read-only or permission refusal, `404` for
an unknown group, `429` for pacing and `502` for a WhatsApp-side failure.

#### Scenario: Unauthenticated call

- **WHEN** a caller omits the bearer token
- **THEN** the response is `401` with a JSON error
