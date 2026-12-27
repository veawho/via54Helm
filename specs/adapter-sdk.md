# via54OmniHub Channel Adapter SDK & Execution Planes

Every external website or social channel integrates with `M2 dispatch` through a pluggable **Channel Adapter** classified into one of three strict execution planes:

## Execution Plane Matrix

| Tier | Execution Plane | Credential Storage | Target Channels |
|---|---|---|---|
| **L1 (`l1_official_api`)** | Server-side Official API / Webhook | OAuth Token / API Key via `via54Askpass` / Env / Vault | Independent Sites (`via54Brand`, WordPress REST, Halo, Ghost, Enterprise Webhook), WeChat OA Draft API, YouTube, TikTok, Facebook, X, Reddit, optional `Postiz` Bridge |
| **L2 (`l2_browser_handoff`)** | Local Chrome MV3 Extension Pre-fill + Human Final Publish Click | **ZERO cloud password/cookie storage** (local pairing token only) | Xiaohongshu (小红书), Douyin (抖音), WeChat Channels (视频号), Kuaishou (快手), Bilibili (B站), Zhihu (知乎), Juejin (掘金), Reddit/X manual fallback |
| **L3 (`l3_local_automation`)** | Isolated optional local plugin (never bundled in core or cloud) | Local isolated browser profile (`via54-webauth`) | Optional batch video upload plugin (strictly air-gapped from `via54SocialROIPro`) |

## Adapter Contract

Every adapter implements two deterministic methods:

1. `prepare(content: CanonicalContent, options: dict) -> PreparedPayload`
   - Applies platform-specific formatting, title/body/tag limits, aspect ratio hints, and auto-injects UTM parameters (`utm_source=<platform>`, `utm_medium=social|article`, `utm_campaign=<campaign_id>`, `utm_content=<content_id>__<publication_id>`).
2. `execute(prepared: PreparedPayload, mode: "dry_run" | "live") -> DeliveryResult`
   - **L1**: Validates destination URL against SSRF private-IP guard (unless explicitly whitelisted for local dev), calls official endpoint (or renders dry-run payload), and returns `external_url` + `external_post_id`.
   - **L2**: Creates a `HandoffTicket` (`status = "pending_human_publish"`) containing zero credentials; Chrome Extension claims the ticket, fills the native creator UI, and posts the live receipt URL back via `POST /api/v1/tickets/{ticket_id}/receipt`.
