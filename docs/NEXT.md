# NEXT — fintrack — 2026-12-30 12:32

## Where we are
The web frontend is live on Dokploy at https://fintrack.devnerds.cloud, deployed from `feature/saas`; web login works (confirmed by the project owner).
The API URL is baked in at build time from the Dokploy Build-time Argument `VITE_API_BASE_URL=https://api.fintrack.devnerds.cloud/api`.
In flight: creating a new ledger fails in the Android app (reported, cause not yet known).

## Decided this session
- 2026-12-30 — Deploy the frontend with Dokploy build type Dockerfile, repo root as build context — commit 9117ae6, `apps/frontend/Dockerfile`
- 2026-12-30 — Serve the build with nginx, with a fallback to `index.html` for app routes — commit 9117ae6, `apps/frontend/nginx.conf`

## Open — whose move
- Android app cannot create a new ledger: find the cause — developer
- Uncommitted changes in `apps/mobile/eas.json` and `apps/mobile/src/api/client.ts`, which predate this session: commit or discard — project owner

## Next three moves
1. `git diff apps/mobile` — check which API URL the Android build uses.
2. Reproduce ledger creation in the Android app and capture the error or status code.
3. Fix it, then rebuild the app and create a ledger on a device.

## Pointers
- Branch: feature/saas · last commit: 9117ae6 build(frontend): add Dockerfile and nginx config for Dokploy
- Open PRs: not checked (`gh` is not installed here)
- Files that matter right now: `apps/frontend/Dockerfile`, `apps/frontend/nginx.conf`, `apps/frontend/src/api/client.ts`
- The one command to run first: `curl -s https://fintrack.devnerds.cloud/ | grep -o 'assets/index-[^"]*js'`

## History
- 2026-12-30 — Added the frontend Docker build, deployed it to Dokploy, and fixed the login 405 by setting the API URL as a build-time argument.
