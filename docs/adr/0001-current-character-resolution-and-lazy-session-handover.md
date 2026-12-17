# Resolve Current Character at Session Start and Rotate Sessions via Lazy First-Match Handover

Bungie's transitory **Fireteam** component (`1000`) proves which **User**s are online together without exposing each member's **Current Character**, while per-member `GetProfile` calls share a strict ~25 req/s application rate limit with background **Session** ticks. We resolve teammates' **Current Character** (`max(dateLastPlayed)` from `Characters` component `200`) only when `POST /fireteam/sessions` starts **Session**s—piggybacking on the caller's single `GET /fireteam` request (`[1000, 200]`) for the caller themselves and on `[200, 202, 1100]` when Competitive tracking is enabled—and handle mid-session Guardian switches via lazy **Session Handover** on background ticks once a Crucible match completes on the new **Character**.

## Considered Options

- **Fan out `GetProfile(200)` for every teammate on `GET /fireteam`:** Rejected because `GET /fireteam` runs on every page load, refresh, and route revalidation, multiplying slow Bungie calls and burning shared rate-limit budget before the **User** even starts a **Session**.
- **Persist sticky per-teammate Guardian defaults in browser cookies:** Rejected because yesterday's saved **Character** overrides whatever Guardian a teammate actually logged into Destiny 2 with today, causing **Session**s to start on offline Guardians.
- **Rotate Active Sessions immediately on Orbit login (`dateLastPlayed` change):** Rejected because brief non-PvP swaps (visiting the Tower, Xur, or grabbing a checkpoint on another Guardian) would prematurely close an ongoing **Active Session** and create empty 0-match ghost **Session**s.
- **Multi-character Sessions:** Rejected because builds, loadouts, class stats, match performances, and profile routes are inherently scoped to a single `(User, Character)` pair.

## Consequences

- Teammate cards on `/fireteam` without an **Active Session** default to automatic **Current Character** resolution on Start (with optional in-page manual pin) rather than pre-displaying a guessed class; if Bungie cannot resolve an auto-targeted member's **Current Character**, `POST /fireteam/sessions` fails atomically with `503` and a `Retry-After` backoff cooldown rather than guessing a cached Guardian.
- Background ticks detect Guardian switches for zero extra `GetProfile` calls by inspecting all characters already returned in `GetProfile([205, 200])`, staging the new **Character**'s pre-match loadout and Competitive rank internally on the open **Active Session** and committing **Session Handover** only after a PvP match lands on the new **Character**.
