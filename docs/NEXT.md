# NEXT — fintrack — 2026-12-30 16:40

## Where we are
Web is live at https://fintrack.devnerds.cloud from `feature/saas`; the Create Ledger form for Android is pushed.
The mobile PIN / fingerprint login is reworked, with 30-day renewing sessions on the backend: tested in a browser against a real backend, NOT on a phone.
That work is pushed; the backend must be deployed before the app build ships.

## Decided this session
- 2026-12-30 — Deploy the frontend with Dokploy build type Dockerfile, repo root as build context — commit 9117ae6, `apps/frontend/Dockerfile`
- 2026-12-30 — Serve the build with nginx, with a fallback to `index.html` for app routes — commit 9117ae6, `apps/frontend/nginx.conf`
- 2026-12-30 — Create ledgers from a form inside the header ledger menu, shown in edit mode only — `apps/mobile/app/_layout.tsx`
- 2026-12-30 — Point the mobile app at https://api.fintrack.devnerds.cloud/api — `apps/mobile/eas.json`, `apps/mobile/src/api/client.ts`
- 2026-12-30 — Mobile sessions renew for 30 days with refresh tokens; web keeps 72 hours — `apps/backend/internal/handlers/sessions.go`, migration 016
- 2026-12-30 — PIN stays 4 digits, setup offered after login and skippable, 10 wrong tries force a password login — `apps/mobile/src/lib/pinPolicy.ts`

## Open — whose move
- Confirm the backend deployed and created the `refresh_tokens` table — project owner
- Build an Android APK on Node 22 and test PIN, fingerprint and Create Ledger on a phone — project owner

## Next three moves
1. In Dokploy, open the backend log and confirm that migration `016_add_refresh_tokens` was applied.
2. `nvm use 22 && cd apps/mobile && eas build --platform android --profile preview`, after the backend is deployed.
3. On the phone: log in, set a PIN and fingerprint, lock with a half-filled form open, unlock, then use Forgot PIN.

## Pointers
- Branch: feature/saas · last commit: see `git log -1`
- Open PRs: not checked (`gh` is not installed here)
- Files that matter right now: `apps/backend/internal/handlers/sessions.go`, `apps/mobile/src/context/AppLockContext.tsx`, `apps/mobile/src/components/LockScreen.tsx`, `apps/mobile/app/security/pin.tsx`
- The one command to run first: `git status -sb`

## History
- 2026-12-30 — Added the frontend Docker build, deployed it to Dokploy, and fixed the login 405 by setting the API URL as a build-time argument; built the missing Create Ledger form in the Android app; reworked mobile PIN / fingerprint login.
