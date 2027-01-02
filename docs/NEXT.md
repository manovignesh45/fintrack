# NEXT — fintrack — 2027-01-02 14:50

## Where we are
The AI assistant (backend and web) is committed on `feature/saas` but NOT pushed; tested against a fake Claude server, never the real API from this branch.
The new web layout (Quick Notes in the centre of the bottom bar, More in the profile menu, Templates under More, Assistant as a round button on Transactions) is committed and checked in a browser, but NOT pushed.
Already pushed, deployment not confirmed: the "For reference only" toggle and the 30-day mobile sessions.

## Decided this session
- 2027-01-02 — Bring the assistant from `feat/ai-assistant` into `feature/saas`, backend and web only — commit 40be89d
- 2027-01-02 — Model is set by `ASSISTANT_MODEL`, default `claude-haiku-5-5` — commit 40be89d, `apps/backend/internal/handlers/assistant.go`
- 2027-01-02 — The assistant reports reference-only bills separately from paid and due — commit 40be89d, `apps/backend/internal/handlers/assistant_tools.go`
- 2027-01-02 — More opens from the web profile menu, as on Android; Templates moved under More — `apps/frontend/src/App.tsx`
- 2027-01-02 — Quick Notes is the centre tab of the web bottom bar but not part of the swipe strip; the Assistant takes its old places (round button on Transactions, More); Commitments is always shown so there are five tabs — `apps/frontend/src/App.tsx`

## Open — whose move
- Approve pushing the assistant and layout commits to `feature/saas` — project owner
- Set `ANTHROPIC_API_KEY` and `ASSISTANT_ALLOWED_USERS` on the production backend (registration is open and messages are billed) — project owner
- Decide whether to hide the Assistant button for users who are not allowed to use the assistant — project owner
- Decide whether to bring over the mobile assistant; it exists only in git `stash@{0}`, do not drop it — project owner
- Confirm migrations 016 and 017 were applied in production — project owner
- Build an Android APK on Node 22 and test PIN, fingerprint, Create Ledger and the reference toggle on a phone — project owner
- Progress % is by amount on web but by item count on mobile; decide whether to match them — project owner

## Next three moves
1. Once approved: `git push origin feature/saas`
2. In Dokploy, set the two assistant variables, deploy the backend, look for `AI assistant enabled: model=claude-haiku-5-5` and migrations 016 / 017 in its log, then deploy web.
3. On the live site, send the assistant one real message, then open More from the profile menu on a phone.

## Pointers
- Branch: feature/saas · last commit: see `git log -1`
- Open PRs: not checked (`gh` is not installed here)
- Files that matter right now: `apps/frontend/src/App.tsx`, `apps/backend/internal/handlers/assistant.go`, `apps/backend/.env.example`, `DEPLOYMENT.md`
- The one command to run first: `git status -sb`

## History
- 2027-01-02 — Brought the AI assistant into `feature/saas` with Haiku as default, and reworked the web navigation around it.
- 2027-01-01 — Added the "For reference only" toggle and the Others group for commitments on backend, web and mobile.
- 2026-12-30 — Added the frontend Docker build, deployed it to Dokploy, and fixed the login 405 by setting the API URL as a build-time argument; built the missing Create Ledger form in the Android app; reworked mobile PIN / fingerprint login.
