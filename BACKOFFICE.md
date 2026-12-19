# School Monitor Backoffice

The backoffice runs inside the monitor's Go process and uses its existing SQLite database. It provides authenticated inspection of events, messages, analyses, notifications, integration state, operational settings, and administrative activity. Event editing and duplicate approval are reserved for a later release.

## Configuration

| Variable | Purpose | Default |
| --- | --- | --- |
| `BACKOFFICE_ENABLED` | Enable the HTTP interface with the exact value `yes`. | Disabled |
| `BACKOFFICE_ADDR` | HTTP listener address. Containers normally use `0.0.0.0:8080`. | `127.0.0.1:8080` |
| `BACKOFFICE_ADMIN_PASSWORD_HASH` | Administrator password hashed with bcrypt, cost 10–16. | Required when enabled |
| `BACKOFFICE_SESSION_SECRET` | Random secret of at least 32 characters for session CSRF protection. | Required when enabled |
| `BACKOFFICE_ALLOW_HTTP` | Explicit temporary HTTP access from private or loopback client addresses. | Disabled |
| `BACKOFFICE_DEV_HTTP` | HTTP development mode, restricted to a loopback listener and client. | Disabled |
| `BACKOFFICE_TLS_CERT` | Mounted TLS certificate used by the built-in server. | Unset |
| `BACKOFFICE_TLS_KEY` | Mounted TLS private key; required together with the certificate. | Unset |
| `BACKOFFICE_TRUSTED_PROXIES` | Comma-separated CIDRs of trusted HTTPS reverse proxies. Only these peers may supply `X-Forwarded-Proto: https`. | Unset |

Generate the administrator password hash with `go run . hash-password` or the compiled application's `hash-password` command. The command reads a 12–72 byte password without echo in an interactive terminal and prints only its hash. Generate a separate random session secret with a password manager or `openssl rand -hex 32`. Enter both values in Portainer's stack environment; do not commit them, put them in an image, or include them in support logs.

The installation owner explicitly selected temporary private-network HTTP access until HTTPS is available. The prepared stack binds to `192.168.1.81:8088` and sets `BACKOFFICE_ALLOW_HTTP=yes`. Access the panel at `http://192.168.1.81:8088/backoffice/` after deployment. Session cookies remain HttpOnly and SameSite Strict; their Secure flag is disabled for this explicit HTTP mode. Change this setting to `no` when configuring HTTPS. No public exposure or router changes are part of this installation.

## Operational settings

The first startup seeds persisted settings with the current display name and timezone, a 14-day alert window, a 21:00 daily summary, and enabled analysis, alert creation, summaries, and delivery. Later restarts preserve saved values. Environment variables still control credentials, the monitored group identifier, integration endpoints, and the external-processing permission.

Settings changes are audited and apply to the next worker cycle. A running operation finishes with the settings snapshot it started with. Separate switches control new analyses, creation of individual alerts, creation of summaries, and delivery of the existing queue. Pausing analysis does not stop message ingestion. Pausing delivery preserves pending records.

The panel cannot override `ALLOW_EXTERNAL_PROCESSING`. When it is not `yes`, local queries and previews remain usable but connections, external tests, analysis, and delivery remain disabled. Integration configuration failures also leave the panel available for diagnosis.

The summary preview does not save settings, enqueue messages, or change the daily summary marker. Retry is available only for pending notifications and is executed by the single worker, with a final delivery-state check. Repeated requests cannot bypass that check. The Telegram delivery guarantee is still at least retryable delivery, with possible duplication after an interrupted remote confirmation.

## History and privacy

New analysis runs preserve the model, prompt version and text, settings revision, analyzed batch, prior context, known-event snapshots, and accepted, ignored, or rejected candidates. Event revisions and notifications are committed atomically with message processing. Failed or interrupted analyses leave messages pending. Delivery attempts distinguish confirmed, failed, and interrupted outcomes.

An event's provenance identifies messages analyzed together; it does not assert that every message in that batch is a direct source. Existing records retain unknown history rather than fabricated timestamps or relationships. Queries are paginated, and output is escaped in the interface.

Analysis history duplicates some message and event context and increases database size. The overview exposes record counts. There is no automatic history retention or deletion workflow in this release; agree on a retention policy before implementing cleanup. Protect the existing data volume and its backups as private conversation data.

## Portainer rollout

Target: Portainer at `http://192.168.1.81:9000/`, environment `local` (ID `3`), existing stack `school-monitor` (ID `2`). The prepared configuration is `portainer-backoffice-stack.yaml`; the previous production configuration remains available for rollback.

1. **Completed 2026-11-27:** built `school-monitor:20261127-backoffice-v2` on the Linux ARM64 host. The Dockerfile ran the Go tests before compiling; all passed. The image ID is `sha256:99a6f0d26a2ad85fcfc030efbb2f9b8506872933db001ca918bc027aee196090`.
2. Verify port `8088` is available and inspect the existing container's actual data-volume name. Keep the old image and stack configuration.
3. **Completed 2026-11-28 UTC:** ran a temporary container from the new image with the same data volume mounted at `/data`, no network, and the command `backup`. It did not start a second monitor. The backup command opened the original databases read-only, used SQLite's backup interface to include committed WAL contents, verified database integrity, and created `/data/backups/20261128T001737.603650279Z/` with both databases and a checksum manifest. The container log confirmed `Backup completed`; its exit code was `0`. This snapshot was taken while the monitor was running; SQLite's backup API provides consistent per-database snapshots, though the two databases are not a single cross-database transaction.
4. **Completed:** the existing stack runs the new image, retains its data volume and Hermes network, and exposes the backoffice at `http://192.168.1.81:8088/backoffice/`. The authenticated dashboard loads in the browser.
5. **Completed:** configured the backoffice and its authentication values directly in Portainer. Keep these values private; never include them in source control, screenshots, or chat.
6. **Partially complete:** container is stable, port `8088` works, and the authenticated dashboard loads. The dashboard reports WhatsApp disconnected. Logs show repeated 60-second waits for an authenticated connection; no QR pairing prompt or explicit rejected/logged-out event was found. DNS and TLS connectivity to `web.whatsapp.com` from inside the container succeed. Before resetting or deleting the WhatsApp session database, verify the account's linked-device status and capture an additional backup if a re-pair is needed.

Migrations add tables and indexes without replacing the existing message, event, outbox, or state tables. Tests exercise the previous repository interface against the migrated schema. If the deployment fails, restore the previous image and stack configuration while preserving the volume. Restore backup files only with the monitor stopped and after accounting for records received after the snapshot.

## Local validation

Use an isolated `DATA_DIR`, a generated test password hash, a random session secret, `BACKOFFICE_ENABLED=yes`, `BACKOFFICE_DEV_HTTP=yes`, `BACKOFFICE_ADDR=127.0.0.1:8089`, and `ALLOW_EXTERNAL_PROCESSING=no`. Start `monitor` and visit `http://127.0.0.1:8089/backoffice/`. This mode does not contact the real integrations.

Run `go test ./...`, `go test -race ./...`, `go vet ./...`, and `node --check internal/adapters/backoffice/web/app.js`. Browser validation should cover login, search and record details, settings persistence, pause controls, side-effect-free summary preview, responsive layout, and logout.

### Portainer Compose indentation

When editing the existing stack, `ports` and `environment` belong under `services.monitor`, at the same indentation as that service's `image`, `volumes`, and `networks` keys. Keep the existing `environment` block and add the backoffice keys inside it. Do not place `environment` at the Compose file root: Portainer rejects it as an unsupported root property before deployment.

### Invalid administrator hash

The container validates `BACKOFFICE_ADMIN_PASSWORD_HASH` at startup. If logs report that it must be a bcrypt hash with cost 10–16, the container will restart and the backoffice will not listen on port `8080`. Run `go run . hash-password` locally, enter the chosen password at its hidden prompt, and set only the printed bcrypt hash in Portainer. Do not put the plaintext password in this variable or send it through chat.

Bcrypt hashes contain `$` characters. If the hash is written literally in the Compose YAML, escape each `$` as `$$` so Compose passes it through unchanged (for example, the `$` delimiters in `$2a$10$...` become `$$2a$$10$$...`). If using Portainer's stack environment-variable form instead, store the original hash there and reference it in the Compose file as `${BACKOFFICE_ADMIN_PASSWORD_HASH:?Set the administrator password hash}`; do not double the characters in the stored value.

### Vincular WhatsApp e configurar Hermes

Em **Integrações**, clique em **Mostrar QR code**. No WhatsApp do celular, abra **Aparelhos conectados → Conectar um aparelho** e escaneie o código. O painel acompanha a renovação do código e confirma a conexão. O monitor precisa estar autorizado com `ALLOW_EXTERNAL_PROCESSING=yes` e ter as configurações de grupo e integrações válidas. A sessão fica em `/data/whatsapp.db`.

Em **Chave da API Hermes**, informe a chave e clique em **Salvar chave**. O monitor, o teste do painel e o comando `check-hermes` consultam o valor salvo em `/data/monitor.db`. Enquanto não houver chave salva, usam a configuração do ambiente. Para trocar a chave, salve o novo valor. A chave fica em texto claro no volume e nas cópias do banco. Restrinja o acesso a esses arquivos e use HTTPS para administrar o painel.

### Monitorar todos os grupos

Em **Configurações**, marque **Monitorar todos os grupos do WhatsApp** e salve. A mudança vale para as próximas mensagens recebidas pela conta vinculada, inclusive em grupos dos quais ela passar a participar. Conversas privadas, canais, status e mensagens enviadas pela própria conta ficam fora da coleta. O modo inicial acompanha apenas o `GROUP_JID` da stack. No modo de todos os grupos, essa variável é opcional.

Cada lote enviado ao Hermes contém mensagens e eventos conhecidos de um único grupo. No modo coletivo, cada alerta, atualização e item do resumo informa o nome do grupo no WhatsApp. Se o nome ainda estiver indisponível, o monitor mostra o JID. Registros sem JID aparecem com origem desconhecida. Ao desativar a opção, a coleta volta ao grupo configurado. Mensagens já recebidas continuam na fila e eventos já registrados seguem as regras de retenção.

Para voltar ao modo individual, configure um `GROUP_JID` válido na stack. Se o identificador estiver ausente ou malformado, o painel mantém o modo coletivo. O resumo diário conta todas as mensagens recebidas no dia local, inclusive após troca de modo. Registros antigos sem origem comprovada permanecem separados dos grupos identificados.
