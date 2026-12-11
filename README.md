<div align="center">
  <p>
    <img src="assets/readme/banner.svg" width="100%" alt="TokenRouter, an open source LLM gateway. Messages, Responses, Chat Completions, and Gemini requests enter one endpoint and are routed to upstream platforms such as Anthropic, OpenAI, and Gemini, with failover when an upstream returns an error." />
  </p>

  <p>
    <a href="https://github.com/tingxias/TokenRouter/actions/workflows/verification.yml"><img src="https://img.shields.io/github/actions/workflow/status/tingxias/TokenRouter/verification.yml?branch=main&style=flat-square&label=CI&logo=githubactions&logoColor=white&labelColor=27272A" alt="Verification" /></a>
    <a href="https://github.com/tingxias/TokenRouter/releases"><img src="https://img.shields.io/github/v/release/tingxias/TokenRouter?display_name=tag&style=flat-square&label=release&labelColor=27272A&color=3F3F46" alt="Release" /></a>
    <a href="https://github.com/tingxias/TokenRouter/pkgs/container/tokenrouter"><img src="https://img.shields.io/badge/container-ghcr.io%2Ftingxias%2Ftokenrouter-3F3F46?style=flat-square&logo=docker&logoColor=white&labelColor=27272A" alt="Container: ghcr.io/tingxias/tokenrouter" /></a>
    <a href="LICENSE"><img src="https://img.shields.io/badge/license-LGPL--3.0--or--later-3F3F46?style=flat-square&labelColor=27272A" alt="License: LGPL-3.0-or-later" /></a>
    <a href="https://discord.com/invite/7XZzukhX4E"><img src="https://img.shields.io/badge/Discord-join-5865F2?style=flat-square&logo=discord&logoColor=white&labelColor=27272A" alt="Discord" /></a>
  </p>

  <p><strong>English</strong> · <a href="README_ZH.md">简体中文</a> · <a href="#fork-highlights">Fork highlights</a> · <a href="#plugins">Plugins</a> · <a href="#quick-start">Quick Start</a> · <a href="#documentation">Documentation</a></p>
</div>

## Overview

TokenRouter is an open source unified LLM gateway. It puts model services from Anthropic, OpenAI, Gemini, and other vendors behind one endpoint, so a client can call models from different vendors with a single API key.

> [!WARNING]
> Commercial API gateway services are permitted under the applicable open-source licenses. You must not impersonate the official TokenFlux service or use names, logos, domains, interfaces, or promotional materials that misleadingly suggest official operation, authorization, partnership, or endorsement by TokenFlux. Commercial operators are encouraged to customize the frontend and clearly identify the actual operator. The relevant rights holders reserve the right to seek corrective action under applicable law for infringement or such confusion. See the [Commercial Use and Branding Notice](BRANDING_EN.md).

## About this fork

This repository is an independently maintained fork of [TokenFlux/TokenRouter](https://github.com/TokenFlux/TokenRouter). It imports upstream updates on its own schedule and maintains additional provider, media, billing, and operations work. Fork versions and release timing are managed separately from upstream. Use this repository's [Releases](https://github.com/tingxias/TokenRouter/releases) and container images for this build.

## Screenshots

### Dashboard

<img src="assets/screenshots/dashboard-dark.jpg" alt="TokenRouter Dashboard · Dark mode" width="1600" />

### Model Marketplace

<img src="assets/screenshots/models-dark.jpg" alt="TokenRouter Model Marketplace · Dark mode" width="1600" />

<details>
<summary>Light mode screenshots</summary>

### Dashboard

<img src="assets/screenshots/dashboard-light.jpg" alt="TokenRouter Dashboard · Light mode" width="1600" />

### Model Marketplace

<img src="assets/screenshots/models-light.jpg" alt="TokenRouter Model Marketplace · Light mode" width="1600" />

</details>

Visit the service officially operated by TokenFlux at [tokenflux.com](https://tokenflux.com).

Service operated by lhchengAI: [sub.lhcheng.com](https://sub.lhcheng.com).

## Capabilities

| Area | What you can do |
| --- | --- |
| Model access | Accept Anthropic Messages, OpenAI Responses, Chat Completions, and Gemini requests, and convert between the protocols a group allows |
| Upstream platforms | Connect Anthropic, OpenAI, Gemini, Antigravity, Grok, Qoder, Kimi, Zhipu, and DeepSeek through OAuth accounts, API keys, AWS Bedrock, or Vertex AI |
| Routing and retries | Pick an upstream by model, protocol support, rate limit state, and sticky sessions, and move to the next one when an upstream fails |
| Access control | Manage users, teams, groups, and API key quotas, concurrency, and RPM limits. Sign in with email and password, passkeys, two-factor authentication, GitHub, Google, LinuxDo, OIDC, WeChat, or DingTalk |
| Billing and payments | Charge by usage, with balance, subscription plans, quota packs, redeem codes, and referral rebates. Built-in payments support EasyPay, Alipay, WeChat Pay, Stripe, Airwallex, Infini, and EPUSDT (EPay protocol) |
| Content moderation | Block requests with keyword and hash rules, and ban offending users automatically |
| Admin dashboard | Browse usage logs and statistics, set up alerts and email reports, and upgrade or roll back online. The creative studio generates and edits images in the browser. The UI is available in Simplified Chinese and English |
| Plugins | Add user and admin pages, HTTP APIs, and scheduled tasks. Install, configure, update, and roll back plugins from the admin dashboard |

## Fork highlights

| Area | Maintained features |
| --- | --- |
| Provider management | Supplier presets, named and batched API keys, per-key usage, credential rotation, and model synchronization. See [provider maintenance](docs/operations/provider_maintenance.md). |
| Operations notifications | Email and Feishu delivery for alerts, scheduled reports, provider balance and quota warnings, and payment or refund lifecycle events. Customer-facing payment emails keep their existing flow. See [monitoring and alerts](docs/operations/ops_monitoring_and_alerting.md). |
| Images and pricing | Browser-based image generation and editing, queued image jobs, and marketplace pricing for supported output options. See [creative studio](docs/domains/creative_studio.md) and [routing and billing](docs/domains/routing_and_billing.md). |
| Video | Grok video tasks and Seedance tasks through OpenAI API-key providers, with completed video usage billed by output duration. See the [provider capability matrix](docs/interfaces/upstream_provider_matrix.md). |
| API key workflow | Import compatible API keys into the Magpie desktop app. See [model catalog and marketplace](docs/interfaces/model_catalog_and_marketplace.md#magpie_key_import). |

### Protocols and Endpoints

| Type | Common endpoints |
| --- | --- |
| Anthropic Messages | `POST /v1/messages` |
| OpenAI Responses / Chat | `POST /v1/responses`, `POST /v1/chat/completions` |
| Gemini | `POST /v1beta/models/{model}:generateContent`, `POST /v1beta/models/{model}:streamGenerateContent` |
| WebSocket | `GET /v1/responses`, `GET /v1/realtime` |
| Embeddings | `POST /v1/embeddings` |
| Images | `/v1/images/generations`, `/v1/images/edits`, `/v1/images/batches` |
| Video | `/v1/videos/generations`, `/v1/videos/edits`, `/v1/videos/extensions` |
| Voice | `/v1/tts`, `/v1/stt`, `/v1/custom-voices` |
| Search | `/v1/web_search`, `/v1/x_search`, `/v1/alpha/search` |
| Models and usage | `GET /v1/models`, `GET /v1/usage` |

The [upstream provider capability matrix (Chinese)](docs/interfaces/upstream_provider_matrix.md) lists which upstream platforms serve each endpoint.

## Plugins

Plugins extend TokenRouter with custom features without modifying the core application. The [daily check-in plugin](https://github.com/TokenFlux/tr-plugin-checkin), for example, adds a user check-in page, balance rewards, and an admin history page.

- Install from the built-in catalog or a custom source, or upload a `.tar.gz` package in **Plugin Management** (`/admin/plugins`). Review requested permissions before installation.
- Configure settings and operation limits, inspect logs and resource usage, and enable, disable, or restart plugins. Updates support rollback to the previous version; failed startup during an update triggers an attempt to restore the old version.
- Build user and admin pages, HTTP APIs, and scheduled tasks. Granted host permissions allow plugins to query usage, adjust balances, issue redeem codes, grant subscriptions, or send email. Each plugin has its own KV storage namespace.

The MIT-licensed Go and Web SDKs support backend processes and Vue pages. Start with the [official template](https://github.com/TokenFlux/tokenrouter-plugin-template) and [plugin development guide (Chinese)](docs/guides/plugins/index.md).

Plugins run as administrator-trusted code, without an OS or browser sandbox. Custom model providers are not currently supported. See [plugin operations (Chinese)](docs/operations/plugin_operations.md) for installation, recovery, and backup details.

## Quick Start

This fork publishes multi-architecture container images and platform-specific binaries from its [Releases](https://github.com/tingxias/TokenRouter/releases). The GHCR image is `ghcr.io/tingxias/tokenrouter`; the `latest` tag follows the most recent full release.

```bash
docker pull ghcr.io/tingxias/tokenrouter:latest
```

To use the Compose stack in this repository, clone the fork and create `deploy/docker-compose.fork.yml` with this image override:

```yaml
services:
  tokenrouter:
    image: ghcr.io/tingxias/tokenrouter:latest
```

Copy the environment template, set a unique `POSTGRES_PASSWORD`, then start the stack:

```bash
git clone https://github.com/tingxias/TokenRouter.git
cd TokenRouter
cp deploy/.env.example deploy/.env
docker compose --env-file deploy/.env \
  -f deploy/docker-compose.yml \
  -f deploy/docker-compose.fork.yml up -d
```

Open `http://localhost:8080` after startup. If `ADMIN_PASSWORD` is blank, retrieve the generated password from the first-start logs:

```bash
docker compose --env-file deploy/.env \
  -f deploy/docker-compose.yml \
  -f deploy/docker-compose.fork.yml logs tokenrouter | grep "Generated admin password"
```

To pin a release, replace `latest` in the image override with a version listed on the Releases page.

The included `deploy/install.sh` and `deploy/docker-deploy.sh` still fetch TokenFlux upstream releases and files. Use the Compose override above for this fork. The [deployment guide](docs/guides/deployment/index.md) covers configuration, backups, and upgrades.

## Development

The backend is written in Go and the frontend in Vue 3. To run the full stack from source:

```bash
docker compose -f deploy/docker-compose.dev.yml up --build
```

[Development workflow (Chinese)](docs/operations/development_workflow.md) lists the required toolchain versions, how to run the backend and frontend separately, and the test commands.

## Documentation

- [Usage and operations guides (Chinese)](docs/guides/index.md): deployment, payment setup, and external integrations.
- [Engineering documentation (Chinese)](docs/index.md): architecture, business rules, interfaces, and operational constraints. Start here before changing code.
- [Upgrade notes (Chinese)](docs/operations/upgrade_notes.md): changes to watch for in each release.

## License

This project is distributed under the [GNU Lesser General Public License v3.0 or later](LICENSE).

The `plugin-sdk/` directory uses the [MIT License](plugin-sdk/LICENSE).

Copyright (c) 2026 Wesley Liddick & TokenFlux

## Star History

<a href="https://star-history.com/#tingxias/TokenRouter&Date">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=tingxias/TokenRouter&type=Date&theme=dark" />
    <img src="https://api.star-history.com/svg?repos=tingxias/TokenRouter&type=Date" alt="Star History Chart" />
  </picture>
</a>
