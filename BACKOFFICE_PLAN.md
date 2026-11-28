# School Monitor Backoffice Implementation Plan

Build an authenticated backoffice inside the existing Go application so the operator can inspect monitoring activity, investigate failures, and change operational settings without editing the Portainer stack. Keep the current WhatsApp ingestion, Hermes analysis, SQLite persistence, and Telegram delivery behavior as the baseline.

The first-release implementation is present in the working tree. Automated migration, workflow, authentication, HTTP, backup, and concurrency tests pass, and the local browser preview has been reviewed. The new ARM64 image is running in the existing Portainer stack, the pre-activation database/session backup is verified, and the authenticated backoffice is available on the private LAN. Production validation is not complete: WhatsApp remains disconnected and the worker logs timeouts while waiting for an authenticated connection. Configuration and rollout instructions are in [the backoffice guide](BACKOFFICE.md).

## Release scope

### First release

| Area | Capabilities |
| --- | --- |
| Overview | Connection state, last cycle, last successful analysis, pending messages, pending deliveries, recent errors, and upcoming events. |
| Events | Paginated search by title, date range, and internal status; event details and available analysis history. |
| Messages | Paginated search by date, text, sender, and processing state; original text and associated analysis runs. |
| Analysis history | Input batch, processing outcome, accepted events, ignored duplicates, validation failures, duration, and model and prompt version. |
| Notifications | Pending and sent notifications, body preview, recorded delivery attempts, errors, and a request to retry an existing pending notification. |
| Settings | Display name, alert window, summary time, operational timezone, and independent controls for analysis, new event alerts, summaries, and delivery. |
| Summary preview | Preview eligible events and the generated body without enqueueing or sending anything. |
| Integrations | Read-only connection and configuration status, active prompt inspection, and an explicit synthetic Hermes connection check. |
| Administration | Single administrator login, logout, session expiry, and an audit trail for settings and operator commands. |

Keep Telegram alerts, summaries, and generated event text in Portuguese. Use English for technical logs, errors, prompts, HTTP contracts, schema names, and identifiers. Use Portuguese for operator-facing interface labels and explanations.

### Second release

- Edit an event's title, date, and action with revision history and conflict detection.
- Archive and restore events without deleting the underlying records or source messages.
- Review duplicate candidates that contain a material change, such as a cancellation.
- Explicitly approve an event update and choose whether to notify the family.
- Resend an already delivered notification only through a separate, clearly identified action.
- Edit and activate versioned prompts or change the Hermes model through validated configuration workflows.

The first release must retain the current exact title-and-date deduplication rule. It must not silently introduce different treatment for cancellations or change whether an existing event generates an alert.

## Architecture

Use one Go process and one Docker image. Run the HTTP server and the monitor worker under the same application lifecycle, sharing application modules and the existing SQLite database. Continue to run only one active monitor instance against a WhatsApp session and data volume.

Render the interface with Go HTML templates, embedded CSS, and small JavaScript modules for filters, polling, previews, and command status. Use the standard HTTP server. Avoid adding a separate frontend deployment or build pipeline for the first release.

| Module | Responsibility and interface |
| --- | --- |
| Monitoring application | Own analysis, deduplication, summary generation, and delivery behavior behind the existing application interfaces. Accept an immutable settings snapshot for each cycle. |
| Backoffice application | Provide dashboard queries, paginated searches, settings validation, summary previews, and audited operator commands. HTTP handlers call this interface instead of accessing SQL or integration clients directly. |
| Worker control | Own the single monitor execution loop, integration lifecycle, runtime status, and serialized execution of operator commands. Expose status and command submission through a small interface. |
| SQLite adapter | Implement versioned migrations, bounded queries, settings storage, run history, delivery attempts, sessions, commands, and audit writes. Keep network calls outside transactions. |
| HTTP adapter | Handle authentication, authorization, input decoding, CSRF protection, response codes, templates, and assets. |
| Integration adapters | Report connection transitions and execute the existing WhatsApp, Hermes, and Telegram operations without knowing about the web interface. |

Keep the existing Repository interface focused on monitoring transactions. Introduce cohesive query and administration interfaces where the backoffice actually needs different behavior; do not add every screen's query method to all existing monitoring test doubles.

The main test seam remains the application interface with temporary SQLite and simulated external integrations. Authenticated HTTP tests exercise that same behavior through the real HTTP adapter.

## Runtime and settings behavior

### Availability

The HTTP server must remain usable when the worker is paused, WhatsApp is disconnected, Hermes fails, or Telegram is unavailable. A 180-second integration request must not hold a lock that prevents the interface from serving reads or saving settings.

Refactor the current startup path, which waits indefinitely when external processing is disabled and exits on integration setup failures. Start the configured backoffice independently; represent worker configuration errors and connection failures in its status. Retry recoverable connection failures with bounded backoff and prevent concurrent reconnection attempts. Unrecoverable local storage or HTTP startup failures must still be reported clearly.

Keep the `groups` and `check-hermes` commands working as separate commands without starting the web interface.

### Configuration ownership

| Source | Values |
| --- | --- |
| Portainer environment or mounted secrets | WhatsApp group identifier, Telegram token and destination, Hermes URL/model/credentials, data directory, administrator password hash, HTTP binding, backoffice activation, session security settings, and external-processing consent. |
| SQLite operational settings | Group display name, alert window, summary schedule, operational timezone, analysis activation, event-alert creation, summary generation, and delivery activation. |

Seed operational settings once on migration. Preserve the current display name and timezone from the environment, a 14-day window, a 21:00 summary time, and enabled monitoring behaviors. Once created, persisted settings are authoritative; restarting must not overwrite them with defaults.

Retain `ALLOW_EXTERNAL_PROCESSING=yes` as the environment-controlled permission for external operations. The backoffice cannot turn this permission on. When it is absent, local queries and summary previews can work, but WhatsApp connections, analysis, delivery, and synthetic integration checks remain disabled in monitor mode.

Proposed new environment settings are `BACKOFFICE_ENABLED`, `BACKOFFICE_ADDR`, `BACKOFFICE_ADMIN_PASSWORD_HASH`, and `BACKOFFICE_SESSION_SECRET`. Enable the backoffice explicitly so existing deployments retain their behavior until configured. Missing required authentication configuration must never result in an unauthenticated interface.

### Operational controls

| Setting | Default and validation | Effect |
| --- | --- | --- |
| `group_display_name` | Existing configured name; nonempty after trimming, maximum 100 characters. | Changes newly generated headings and display labels. |
| `alert_window_days` | 14; integer between 1 and 90. | Changes eligibility for newly analyzed events and summary previews/generation. |
| `summary_time` | 21:00; valid 24-hour local time. | Sets the earliest summary generation time for the local day. |
| `timezone` | Existing configured IANA timezone; must load successfully. | Controls future receipt formatting, date comparisons, and daily scheduling. |
| `analysis_enabled` | True. | Stops starting new analyses when false; ingestion, delivery, and summaries follow their own controls. |
| `event_alerts_enabled` | True. | Stops creating new individual alerts; accepted events are still stored. Existing queued alerts are unaffected. |
| `summary_enabled` | True. | Stops generating new daily summaries; existing queued summaries are unaffected. |
| `delivery_enabled` | True. | Stops sending all queued notifications, including startup messages; pending records remain available. |

Save the settings document atomically with a revision number. Concurrent writes with an outdated revision return a conflict rather than overwriting newer changes. The interface shows when changes take effect.

Capture a settings revision at the beginning of a worker cycle and use it throughout that cycle. Changes take effect in the next cycle. Pausing does not cancel an analysis or delivery already in progress; the interface must distinguish “pause requested” from “paused”. Restarts preserve all control values.

Changing the window must not create individual alerts for existing events simply because they become eligible. Changing the summary schedule must not produce a second summary for a day that already has one. Preserve the unique daily notification identity and check historical summary records, including when timezone changes revisit a previously summarized date.

For historical receipt timestamps, compare parsed instants against the selected local day's start and end, rather than comparing timestamp string prefixes across offsets. Keep original receipt timestamps intact. Make relative-date instructions in the Hermes prompt use the selected operational timezone instead of hard-coding Buenos Aires.

## Persistence and traceability

Add a migration mechanism with a schema version, transactional application, and an explicit supported upgrade path from the existing database. New migrations must preserve WhatsApp session storage, messages, events, outbox entries, and daily-summary state.

| Storage change | Purpose |
| --- | --- |
| Operational settings and revision | Persist validated controls and scheduling values. |
| Analysis runs | Record start/end times, state, sanitized failure, model, settings revision, and English prompt snapshot/version. |
| Analysis inputs | Link the new-message batch and previous-message context to the run; preserve known-event snapshots for that run. |
| Event revisions | Preserve the event snapshot accepted by each successful analysis and later operator changes. |
| Analysis decisions | Record accepted events, ignored duplicates, and rejected results with reason codes and the returned structured candidate where available. |
| Event provenance | Link an accepted event to its analysis run and input batch. |
| Notification metadata and attempts | Link notifications to their generating event/run where known; record attempt time, outcome, and sanitized error. |
| Worker commands | Persist requested operations, idempotency keys, execution state, outcome, and timestamps. |
| Administrator sessions | Store hashed session tokens, expiry, and revocation state. |
| Audit records | Record actor, action, affected record, timestamp, and relevant before/after settings or event revisions. |

Record successful event revisions, decision history, notifications, and processed-message flags in the same successful analysis transaction. Create the run before calling Hermes; persist a failed run without marking its messages processed. On startup, classify abandoned in-progress runs as interrupted while keeping their input messages eligible for retry.

Link an event to the entire analyzed batch initially. The current Hermes contract does not identify which individual message supports each event. Label these as “messages analyzed together”, and distinguish new inputs from previous context. Exact source-message citations require a later contract change with message-ID validation.

Legacy records remain searchable. Show unavailable historical timestamps, attempts, and provenance as unknown; do not fabricate links or reprocess old conversations to populate history. Preserve existing event keys and notification IDs. Do not add a unique title/date constraint that fails on historical duplicates.

Use indexes and bounded queries for dates, processing state, run state, and notification state. Retain the single-connection SQLite design initially, with short transactions; do not hold a transaction while rendering pages or calling integrations. Additive history will increase storage usage, so expose record counts and document manual retention until a separate retention policy is agreed.

## HTTP interface and screens

All data routes require authentication. Search results default to 25 records, permit at most 100 records, and use stable ordering and a cursor. Dates and statuses are validated by the application. HTTP errors contain stable English codes and safe messages; the interface provides Portuguese explanations.

| Interface | Behavior |
| --- | --- |
| `GET /backoffice/` | Dashboard with runtime state, queue counts, recent activity, and upcoming events. |
| `GET /backoffice/events` | Event search and navigation to detail/history. |
| `GET /backoffice/messages` | Original-message search and processing/run detail. |
| `GET /backoffice/analyses` | Analysis-run search, outcomes, inputs, decisions, and sanitized errors. |
| `GET /backoffice/notifications` | Notification body, delivery state, and recorded attempts. |
| `GET /backoffice/settings` | Operational controls with current values, revision, and environment-controlled fields displayed read-only. |
| `GET /backoffice/integrations` | Observed connection state, safe integration configuration, prompt version, and synthetic-test action. |
| `GET /api/admin/overview` | Small status response for polling every 15 seconds while the page is visible. |
| `GET /api/admin/events`, `/messages`, `/analyses`, `/notifications` | Paginated collections and individual detail routes under their respective collections. |
| `GET /api/admin/settings` | Current persisted settings and revision. |
| `PUT /api/admin/settings` | Validate and save settings with the expected revision and an audit record. |
| `POST /api/admin/summary-preview` | Render a summary using supplied valid preview settings without saving settings, changing the daily marker, or sending. |
| `POST /api/admin/notifications/{id}/retry` | Request retry of that existing pending notification through the worker. Reject already sent notifications. |
| `POST /api/admin/integrations/hermes-check` | Queue an explicit synthetic check and return its command identifier. Respect external-processing consent. |
| `GET /api/admin/commands/{id}` | Show queued, running, completed, rejected, or failed command state. |
| `GET /healthz` | Minimal liveness status without private data or integration details. |

Render readable empty, loading, paused, disconnected, and failure states. Keep filters in the URL and preserve them when navigating back from details. Provide usable layouts on a desktop and phone, with keyboard navigation and visible form errors.

Dashboard state must come from explicit runtime signals and persisted run records, not parsing log text. Distinguish disconnected, connecting, connected, paused, misconfigured, and unknown. Show the last successful Hermes operation separately from WhatsApp connection state and the latest Telegram attempt.

Retry commands must not call `Send` from an HTTP handler. The worker serializes them with automatic delivery, rechecks notification state at execution, and uses idempotency keys to avoid duplicate work from double-clicks or repeated HTTP requests. A request made while delivery is paused is rejected with an explanation. Exactly-once delivery remains outside the guarantee.

The synthetic Hermes check uses fictitious input and must not create monitored events or Telegram notifications. The interface must explain that it calls the external analyzer before submission. Connection checks and command status must not block ordinary reads.

## Authentication and access

Use a single administrator account for the first release. Configure a password hash through the deployment environment and verify it using an established password-hashing implementation. Never store or show the plaintext password.

Use random server-side sessions with hashed tokens, a 12-hour expiry, logout revocation, and `HttpOnly` and `SameSite` cookies. HTTPS remains the default remote-access requirement. The owner explicitly authorized temporary HTTP on the private LAN until HTTPS is available; this uses `BACKOFFICE_ALLOW_HTTP=yes`, rejects public client addresses, and disables the cookie Secure flag only for that explicit mode. Keep the separate development HTTP mode restricted to loopback. Rate-limit login attempts and avoid exposing whether a supplied credential was partially correct.

Use same-origin requests and CSRF tokens for state-changing actions. Escape original messages, model output, and event fields in templates; never render them as trusted HTML. Do not offer unrestricted log downloads, arbitrary SQL, filesystem browsing, or integration credentials in the interface.

Check private host port `8088` during deployment preflight and bind it to `192.168.1.81`. The temporary panel URL is `http://192.168.1.81:8088/backoffice/`. Do not expose the panel publicly or change router/firewall rules as part of the default rollout. The existing Portainer HTTP address is an administration destination, not the backoffice URL or its authentication mechanism.

## Implementation milestones

| Order | Deliverable | Completion criteria |
| --- | --- | --- |
| 1 | Versioned storage and operational settings | Existing database upgrades without lost records; settings seed once, validate, survive restart, and reject stale writes. |
| 2 | Runtime lifecycle and policy integration | Web and worker lifecycles are independent; pause and delivery controls behave as specified; settings snapshots control dates, alerts, and summaries; existing behavior remains the default. |
| 3 | Analysis and delivery traceability | New runs show inputs and decisions; successful writes are atomic; failed and interrupted work stays retryable; attempts and runtime states are visible without secrets. |
| 4 | Authenticated HTTP queries | Login/session/CSRF behavior is tested; authenticated searches and detail routes return bounded data; dashboard stays responsive during integration failures. |
| 5 | Backoffice interface | Overview, messages, events, analyses, notifications, settings, and integrations screens work on desktop and mobile with useful empty and error states. |
| 6 | Audited controls and previews | Settings apply next cycle; summary preview has no side effects; pending-notification retry is serialized and idempotent; synthetic Hermes checks do not touch the event/outbox pipeline. |
| 7 | Validation and Portainer rollout | Migration, workflow, HTTP, concurrency, and browser checks pass; backup and rollback are prepared; new image is deployed to the existing stack and smoke-tested. |

Implement in this order. Milestones 4 and 5 may be developed incrementally as each query becomes available, but production access should wait for the authentication and access checks. Event editing and duplicate review begin only after the first release is stable.

## Test plan

Use the existing tests for alert windows, title/date deduplication, transaction rollback, incomplete Hermes replies, reconnect waiting, notification retry, and summary persistence as regression coverage. Add behavior-focused tests at the existing application seam and the new HTTP interface.

| Test area | Required scenarios |
| --- | --- |
| Migration | Upgrade a populated legacy database; repeat startup; preserve session reference and business records; rollback a failed migration; reopen the upgraded database with the previous application before accepting the rollback strategy. |
| Settings | Defaults match production; invalid time, timezone, and window fail; updates persist; stale revision conflicts; settings and audit write atomically. |
| Worker lifecycle | Backoffice responds with consent disabled, missing integration configuration, or disconnected WhatsApp; shutdown stops the worker and HTTP server; only one analysis/delivery executes at once. |
| Policy | Pause preserves ingestion and pending work; alert creation and delivery are independent; changes apply next cycle; preview and real generation use the same policy. |
| Time | Window endpoints, local midnight, timezone changes, offset differences, and daylight-saving transitions; no second summary for an already generated local day. |
| Traceability | Accepted, ignored, invalid, failed, and interrupted analyses have correct history; rollback cannot mark messages processed or leak event/outbox changes. |
| Legacy data | Missing provenance is shown as unknown; old notifications remain deliverable; no invented attempt times or source links. |
| Authentication | Unauthenticated reads and writes fail; valid login works; invalid login is rate-limited; expired/revoked sessions fail; cookie and CSRF behavior is enforced. |
| HTTP and rendering | Bounded filters, stable pagination, invalid input, conflict responses, escaped message/model content, and secret redaction. |
| Commands | Repeated submissions do not duplicate pending delivery; automatic delivery and manual retry cannot race; already sent records are rejected; disabled delivery/consent is respected. |
| External checks | Synthetic Hermes check leaves monitored events, message-processing state, and outbox unchanged. |
| Concurrency | Saving settings and reading pages during analysis is safe; run race-enabled Go tests for worker and HTTP interaction. |
| Browser | Login, overview, search/detail/back navigation, settings persistence, pause/resume, preview, retry status, and mobile layout. |

Do not contact real WhatsApp groups, Hermes accounts, or Telegram chats in automated tests. Use a fixed clock, temporary SQLite, HTTP test servers, and simulated integrations. Run the Go test suite, static analysis, a CGO-enabled Linux ARM64 container build, and relevant race tests before rollout.

## Deployment and rollback

Target the existing Portainer at `http://192.168.1.81:9000/`, environment `local` with ID `3`, stack `school-monitor` with ID `2`. Preserve the existing data volume and `hermes_default` network.

1. Keep the deployed Linux ARM64 image `school-monitor:20261127-backoffice-v2` and the prior `school-monitor:20261127-dedup` image available. The new image was built on the Portainer host and its Dockerfile tests passed.
2. Validate migrations and workflows against a disposable copy of the existing schema and synthetic data. Verify that the prior image tolerates the additive schema before relying on image-only rollback.
3. Select and check the private port and HTTPS path. Configure administrator credentials and session secrets through Portainer, without placing them in source control or image build context.
4. A backup has already been made while the monitor was running, using SQLite backup tooling. The verified directory is `/data/backups/20261128T001737.603650279Z/`; the helper exited successfully. For a future cross-database point-in-time snapshot, stop the monitor first.
5. **Completed:** updated the existing stack, preserved integration settings, volume, and network, enabled the authenticated backoffice, and published the private-LAN port. The new image is running and the panel is accessible.
6. **Partially complete:** container status, panel access, admin session, and port mapping are verified. WhatsApp still reports disconnected. Container DNS resolution and HTTPS connectivity to `web.whatsapp.com` succeed, but the client has not established an authenticated WhatsApp connection; group queries time out after 60 seconds. No QR pairing prompt or explicit rejected/logged-out event appears in the inspected logs. Confirm the linked-device state before attempting any session reset or re-pairing.
7. Change one reversible setting, verify it persists and takes effect on the next cycle, then restore its prior value. Preview a summary without sending it and inspect a successful or empty analysis cycle and delivery status.
8. Check English operational logs and the absence of secret disclosure. Update the production image reference and deployment notes only after these checks pass.

For a compatible additive schema, rollback restores the previous image and stack configuration while preserving the current volume. If compatibility checks fail, use the pre-upgrade backup with the worker stopped and explicitly account for records received after that backup; do not overwrite live data as an automatic rollback step.

## Release acceptance

The first release is complete when an authenticated operator can inspect current and historical activity, change supported settings, pause/resume new analysis, preview summaries, and request pending delivery retries; all actions follow the concurrency and audit rules above; existing monitoring tests pass; and the existing Portainer stack runs the new image with preserved data and session.

Multiple users, multiple groups, public hosting, QR pairing in the browser, event editing, duplicate approval, prompt editing, historical cleanup, and exactly-once delivery remain outside the first release.
