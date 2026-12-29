# new-api-logs-checker

English | [中文](README.md)

A **read-only** channel inspection console for [new-api](https://github.com/QuantumNous/new-api) relays.

A background collector reads new rows from new-api's `logs` table by primary key and pre-aggregates them into a local SQLite database. The web console, scheduled email reports and Telegram alerts only read local data, so **the production database sees almost no extra load**, no matter how often you look.

![dashboard](docs/images/dashboard.png)

## Highlights

- **Easy on the production database**: a read-only account reads new log rows by primary key and aggregates them into local SQLite. Pages, reports and alerts only query local data, no matter how often you look.
- **Every channel in one table**: expand by group → vendor → channel → model, or group → model → channel. Success rate, errors, latency, speed and cost sit side by side, with problems in red.
- **User vs. channel success rate**: the first counts each request by its final result after retries (what users see); the second counts every attempt (how good the channel is).
- **Spots substituted or downgraded models**: shows the model name the upstream actually returned and flags channels whose speed is outside the model's baseline.
- **Tells you when something breaks**: Telegram alerts for error spikes, zero-token replies, slow first tokens, stream interruptions and auto-disabled channels, plus recovery notices.
- **Vendor balances in one place**: new-api / one-api, sub2api, OpenRouter, DeepSeek, SiliconFlow and Moonshot, with low-balance alerts.

## More features

**Metrics**

- Ranges: 15m / 1h / 4h / 12h / 24h / today / yesterday / 7 days, with comparison to the previous period.
- Errors: error rate, top-5 status codes with their messages, stream interruption rate.
- Latency: first token and total (streaming and non-streaming separately) with P50 / P90 / P99, slow-request share and histograms.
- Output: zero / small / large completion counts and rates (configurable threshold); speed uses the same formula as new-api's log page.
- Cost: total, and average per paid call.
- Request-caused errors (400 / 413 by default, configurable) and client disconnects are listed separately and do not count against the user success rate.

**Reports**

- Scheduled email reports, each with its own times, range, groups, recipients and level of detail.
- Scheduled Telegram snapshots of the by-model view, as images or text, without channel names or costs.

**Everyday use**

- Vendors are matched by channel-name keywords or channel tag; rule changes apply to history immediately.
- Adjustable column width, order and visibility; one click hides channel names and costs for sharing screenshots.
- Compact phone layout that puts model and success rate first.

**Security and footprint**

- Random secret URL path (everything else is 404), password login with lockout.
- Column-level database grants: no access to channel keys or user data.
- SMTP password, Telegram token, vendor API keys and access tokens are encrypted at rest and masked in the UI by default.
- Reads new logs every 10 seconds; backfill is throttled, and older history is loaded only during off-peak hours. The container is capped at 0.5 CPU / 256 MB.

## Screenshots

| Error details | Speed distribution and baseline |
|---|---|
| ![](docs/images/detail-errors.png) | ![](docs/images/detail-flow.png) |

| Vendor rules | Email report |
|---|---|
| ![](docs/images/settings-vendors.png) | ![](docs/images/report-email.png) |

**Collector status**: data delay, backfill progress, log parsing health and local database size.

![collector status](docs/images/status.png)

## Quick start

```bash
git clone https://github.com/grok345/new-api-logs-checker.git && cd new-api-logs-checker
cp .env.example .env        # NEWAPI_NETWORK, SOURCE_DSN (read-only account), SECRET_KEY, TZ
mkdir -p data config
docker compose pull && docker compose up -d   # image: ghcr.io/grok345/new-api-logs-checker
docker compose logs checker | head -20         # secret path and initial password
```

**Backup**: settings, the secret path and the password live in `./config` (`settings.json`, `auth.json`); back up that directory and `.env`. `./data` only holds live collected data and needs no backup.

The checker is a **separate compose project** that only joins new-api's docker network, so `up` / `down` / `build` never touch new-api, MySQL or Redis. See [docs/DEPLOY.md](docs/DEPLOY.md) (Chinese) for the read-only account, Nginx and verification steps.

## Development

```bash
cd web && npm ci && npm run build && cd ..
make dev-mock      # built-in deterministic mock source, no MySQL needed → http://127.0.0.1:18090/c-dev/ (password: devpassword)
make dev-db && make mockgen && make dev   # against a real MySQL 8.2 with fake traffic
make test
```

## Compatibility

Verified against new-api v1.0.0-rc.49 / rc.51. Older versions may lack `frt`, `stream_status` or `response_model` in `logs.other`; those metrics then show as empty. Error metrics require `ERROR_LOG_ENABLED=true` in new-api.

## License

[MIT](LICENSE)
