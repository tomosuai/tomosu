# Try it: follow an accepted fix to production

After you accept a fix, Tomosu keeps following it: **merged**, **in the code**, **deployed**, **kept 14 days**, or **reverted**. This guide shows that timeline. You do not need to read any code.

## What you need

- Guide 8 done once: GitHub connected and one fix accepted, so a fix pull request exists. (Without one, you can still see the unlock page in step 4.)
- The demo running (`docker compose -f demo/docker-compose.yml up -d`), or `tomosu run` with your own code indexes.

## Steps

1. Open the finding whose fix you accepted (its page links the pull request). Under the pull request line there is a **Fix safety** card with steps:
   *Pull request opened → Checks followed and repaired 🔒 → Merged → In the code → Deployed → Production checked after the deploy 🔒 → Kept 14 days.*
2. Merge the pull request on GitHub (or let it merge itself). Within five minutes **Merged** gets a tick.
3. When CI builds the code index of the merged commit (the GitHub Action does this on every push to the main branch), **In the code** gets a tick with the commit. When your service runs that commit (its `service.version`), **Deployed** gets a tick with the service's name. Fourteen days after the merge, **Kept 14 days** is ticked. If a later commit removes the fix, the card says **Reverted** instead.
4. Click a step with a lock. The **Fix safety** page shows what is free and what the paid plan adds: following the pull request's checks, watching production after every deploy, a Slack or email alert with a revert ready when something gets worse, and an optional automatic revert. The buttons sign you up for Tomosu cloud with Google or GitHub; until the paid plan is on your account, the steps stay locked.
5. Open the **Dashboard**. **Fixes in flight** counts the fixes at each stage and lists the latest ones, with a locked card for the production check.

From the terminal:

```bash
tomosu fix timeline --engine http://localhost:7600           # every fix
tomosu fix timeline --engine http://localhost:7600 <id>      # one fix
tomosu fix timeline --engine http://localhost:7600 --json    # for scripts
```

## What working looks like

- The finding's card and `fix timeline` agree.
- Nothing is sent anywhere: the timeline is worked out by the engine from its own records, the code indexes and the services it sees.
- Restart the engine: the times already seen (deployed, reverted) stay.

## Start over

The first-seen times live in the engine's state database (`<data-dir>/state/state.db`, table `fix_outcomes`). Deleting those rows only forgets the first-seen times; the timelines are worked out again from the pull requests and indexes.
