# Try it: model assist

**What you'll see:** a model double-checking what the rules found, writing fixes where the rules have none, and spotting a problem no rule covers. You'll also see that nothing the rules found changes.

Model assist uses a model **you** choose, with your own key. For this guide you don't need a key. A **practice model** stands in for it: a small program that answers from recorded answers. It is not a real model and only knows the demo's code. Section 8 shows how to use your own model instead.

**Time:** about 15 minutes.

**You don't need to know how to program.** You'll copy and paste a few commands.

---

## 1. One-time setup

If you followed an earlier guide, you're already set up. Skip to step 2.

Otherwise, do **section 1 of [guide 1](01-live-linking.md#1-one-time-setup)**: install Docker Desktop, download the code and open a terminal in the `tomosu-main` folder.

If you downloaded the code before this guide existed, download it again.

## 2. Start the demo with model assist on

If an earlier demo is still running, stop it first:

```
docker compose -f demo/docker-compose.yml down
```

Then start it with the practice model:

```
docker compose -f demo/docker-compose.yml -f demo/docker-compose.model.yml up -d --build
```

The first time, this takes a few minutes.

## 3. Scan the demo shop's code with model assist

```
docker compose -f demo/docker-compose.yml -f demo/docker-compose.model.yml run --rm assist scan /src/shop
```

**What to look at:**

- **The first line** says model assist is on, which model receives code, that likely secrets are hidden first, and the budget for this run.
- **Lines starting `note: model assist,`** say what each request is for. They give counts only, never code: checking the rules' findings, drafting fixes, and repairing a draft that failed its checks.
- **The 17 findings are the same 17 as without a model** (guide 3). Under each one you'll see:
  - `Tomosu Agent: verified`. The model agrees with the rule, and the ready-made fix stays as it was.
  - `Tomosu Agent: doubts it, ranked lower: …` on one finding. The model thinks it may not be a real problem here, so it moved down the list. It is still shown.
  - `Rule updated by Tomosu Agent` on the N+1 query, the AI rate-limit and the AI quota findings. The rules have no ready-made fix for these, so the model wrote one. It passed the same checks as a ready-made fix: the file still parses, nothing outside the function changed, and the rule no longer matches. It is still marked unverified until your own tests run.
- The **cache stampede** finding has no drafted fix. The practice model's draft failed the checks, was sent back twice with the reason, and still failed. So the written advice stays. A note says so.
- **The last line** counts what happened, for example: `model (openai-compatible practice): 14 confirmed, 1 doubted, 7 fixes drafted, 0 new patterns, 5 of 30 requests used`.

## 4. A problem no rule covers

The practice folder holds code with two problems that **no rule detects**, plus some clean functions:

```
docker compose -f demo/docker-compose.yml -f demo/docker-compose.model.yml run --rm assist scan /src/practice
```

**What to look at:**

- Two findings marked **New rule discovered by Tomosu Agent (your own model): no existing rule matched**: *Unbounded in-memory reservations* and *File handle leaks on error*. Each one comes with a fix drafted by Tomosu Agent.
- The clean functions are not flagged. The practice model also makes **one claim that is wrong**: it quotes code that isn't there. The engine checks each claim against what it knows about the code and **drops** that one.
- The last line says `2 new patterns`.

Findings from Tomosu Agent next to rule findings are shown by default; set `llm.show_suggested: false` to keep them counted but hidden.

## 5. The full reasoning for one finding

Copy any `id f-…` from step 3, then run (replace `ID`):

```
docker compose -f demo/docker-compose.yml -f demo/docker-compose.model.yml run --rm assist explain ID /src/shop
```

The last section, **Model assist**, lists every step the model took on that finding, read from the engine's local memory.

## 6. The week in one summary

```
docker compose -f demo/docker-compose.yml -f demo/docker-compose.model.yml run --rm assist digest
```

You'll see how many runs and requests there were, how many findings were confirmed or doubted, how many drafts passed or failed, and the new patterns. This memory stays on your computer; nothing in it is sent anywhere.

## 7. The same in the engine's web page

The running engine has model assist on too. It works in the background and never slows the page down.

1. Open <http://127.0.0.1:7600/findings> and click a finding. Within a minute of starting, it shows a **model:** chip with the verdict, and any Change drafted by Tomosu Agent under the ready-made one.
2. Open <http://127.0.0.1:7600/agent>. **This week** sums up the agent's work as cards (runs, rule findings checked, fixes drafted, new patterns, your decisions), and **Recent agent work** lists each step.

## 8. Using your own model (optional)

Stop the demo (step 9). Then start it again with your provider's details in front of the command. For example, for OpenAI:

```
TOMOSU_LLM_PROVIDER=openai TOMOSU_LLM_MODEL=<model> TOMOSU_LLM_BASE_URL=https://api.openai.com/v1 TOMOSU_LLM_API_KEY=<your key> docker compose -f demo/docker-compose.yml -f demo/docker-compose.model.yml up -d --build
```

Your code then goes to that provider, and only the functions named in the notes are sent. To see how well your model does on known code, run `make eval-live` (see `bench/llm/README.md`). Once it passes, you can show AI-suggested findings next to rule findings with `TOMOSU_LLM_SHOW_SUGGESTED=true`.

## 9. Reset and stop

```
docker compose -f demo/docker-compose.yml -f demo/docker-compose.model.yml down -v
```

This stops everything and deletes the demo's data, including the model-assist memory.

## What "working" looks like

- With the model on, the same 9 rule findings appear as without it, with the same ready-made fixes.
- Each finding carries a model verdict, and two findings without a ready-made fix get an AI-drafted one.
- The practice folder shows two findings from Tomosu Agent, and the wrong claim is dropped.
- `explain` shows the model's steps, and `digest` and the **Agent** page count them.
