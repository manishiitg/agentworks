# App test: the same actions on a chat in each place

Starts the real Linux desktop app and uses it the way a person does, with a chat on this computer and a chat on an SSH
machine (a second account on the same throwaway runner, installed by the app's own "Connect SSH machine"). Most bugs in
machine chats were actions only ever tried on a local chat; this runs the same list of checks on both.

- Runs on GitHub Actions: `.github/workflows/place-test.yml`, nightly, after merges that touch chats, and by hand
  (Actions › App test › Run workflow). It is not a gate for merges.
- Needs no secret, login or paid AI: `fake-ai.mjs` is a small OpenAI-compatible endpoint that both places use.
- The results table is in the run's summary. Screenshots, the app's logs and the machine's logs are in its artifact.
- A failure on `main` opens one issue, "App test is failing", and closes it when the test passes again
  (`report-issue.mjs`).

Files: `setup-machine.sh` makes the accounts, `run.mjs` drives the app, `checks.mjs` has the checks.
To add a check, add an entry to `checks.mjs`; to add a place, add one to `places` in `run.mjs`.
