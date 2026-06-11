# Deploying DCTS to Fly.io

DCTS is a single always-on process (Go API + embedded React UI + the projector/
scheduler/optimizer background loops) backed by Postgres. The [Dockerfile](Dockerfile)
builds the UI, embeds it in the Go binary, and ships a small runtime image;
[fly.toml](fly.toml) keeps one machine always running and health-checks `/health`.

## One-time setup

1. **Install & log in**
   ```sh
   brew install flyctl        # or: curl -L https://fly.io/install.sh | sh
   fly auth login
   ```

2. **Pick a unique app name** — edit `app` in [fly.toml](fly.toml) (e.g. `dcts-<you>`),
   and `primary_region` (see `fly platform regions`). Then register the app:
   ```sh
   fly apps create <your-app-name>
   ```

3. **Provision Postgres and wire it up.** Either option sets `DATABASE_URL` for the app:

   - **Fly Postgres** (simplest — `attach` injects the secret automatically):
     ```sh
     fly postgres create --name <your-app-name>-db --region <region>
     fly postgres attach <your-app-name>-db -a <your-app-name>
     ```
   - **External (Neon/Supabase)**: copy its connection string and set it yourself:
     ```sh
     fly secrets set -a <your-app-name> DATABASE_URL='postgres://...'
     ```

   The schema is created automatically on first boot (idempotent), so there's no
   migration step.

4. **(Optional) Enable the real LLM.** Without a key the app uses the built-in
   deterministic engine (everything works; decisions are rule-based). To use Mistral:
   ```sh
   fly secrets set -a <your-app-name> MISTRAL_API_KEY='...'
   # optional: fly secrets set -a <your-app-name> LLM_MODEL='mistral-small-latest'
   ```

## Deploy

```sh
fly deploy
fly open          # opens the dashboard
fly logs          # tail the projector/scheduler/optimizer output
```

## Notes

- **Always-on:** `min_machines_running = 1` / `auto_stop_machines = false` keep the
  background loops running. Scaling to zero would pause the orchestration engine.
- **DB connectivity:** Fly Postgres `attach` provides a private-network `DATABASE_URL`.
  If you ever see TLS errors connecting to an external DB, append `?sslmode=require`
  (or `disable` for a private network) to the URL.
- **Secrets** live in Fly, never in the image — `.env` is excluded via
  [.dockerignore](.dockerignore).
- **Redeploy** after code changes with `fly deploy`. Scale the box with
  `fly scale memory 1024` or `fly scale count 1` (keep count at 1 — this is a single
  stateful process, not a horizontally-scaled service).
