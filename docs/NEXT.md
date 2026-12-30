# NEXT — fintrack — 2026-12-30 16:07

## Where we are
The web frontend is live on Dokploy at https://fintrack.devnerds.cloud, deployed from `feature/saas`; web login works (confirmed by the project owner).
The API URL is baked in at build time from the Dokploy Build-time Argument `VITE_API_BASE_URL=https://api.fintrack.devnerds.cloud/api`.
The Android app now has a working Create Ledger form; it type-checks and bundles, but has not been tried on a device.

## Decided this session
- 2026-12-30 — Deploy the frontend with Dokploy build type Dockerfile, repo root as build context — commit 9117ae6, `apps/frontend/Dockerfile`
- 2026-12-30 — Serve the build with nginx, with a fallback to `index.html` for app routes — commit 9117ae6, `apps/frontend/nginx.conf`
- 2026-12-30 — Create ledgers from a form inside the header ledger menu, shown in edit mode only — `apps/mobile/app/_layout.tsx`
- 2026-12-30 — Point the mobile app at https://api.fintrack.devnerds.cloud/api — `apps/mobile/eas.json`, `apps/mobile/src/api/client.ts`

## Open — whose move
- Build and install a new Android APK, then test ledger creation on a device — project owner

## Next three moves
1. `cd apps/mobile && eas build --platform android --profile preview`
2. Install the APK, log in, turn on Edit, tap the ledger name, then Create Ledger; confirm the new ledger becomes active.
3. Try a name that already exists and confirm the error shows under the field.

## Pointers
- Branch: feature/saas · last commit: see `git log -1`
- Open PRs: not checked (`gh` is not installed here)
- Files that matter right now: `apps/mobile/app/_layout.tsx`, `apps/mobile/src/context/LedgerContext.tsx`, `apps/mobile/eas.json`
- The one command to run first: `git status -sb`

## History
- 2026-12-30 — Added the frontend Docker build, deployed it to Dokploy, and fixed the login 405 by setting the API URL as a build-time argument; built the missing Create Ledger form in the Android app.
