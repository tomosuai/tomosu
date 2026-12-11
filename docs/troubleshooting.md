# Troubleshooting

| What you see | What to do |
|---|---|
| `no rules found: pass --rules ...` | Run `make snapshot` — a fresh checkout has no embedded bundle |
| `No path given and no config.yaml found` | Run `tomosu config init` and set `path:`, or give a path: `tomosu scan <path>` |
| `config file ...: ... out of date` | The file's `version` is missing or old, or it has a key this engine does not know. Compare it with the output of `tomosu config init` |
| `no finding f-... in ...` | Ids depend on the code, the repository name and the rules. Run `scan` again for current ids, from the folder whose `config.yaml` you use (or pass `--repo`) |
| `model provider answered 401 Unauthorized` | The API key is wrong, expired or not set in this terminal: `echo ${#OPENAI_API_KEY}`, then export it again |
| `no drop-in change for this one` | The rule has no template, or it does not fit this file. Use the model (`llm.enabled: true`) or apply the guidance by hand |
| `model assist took longer than llm.max_run_time` | The provider is slow; the rules' findings are shown unchanged. The work finished by then is kept. Raise `TOMOSU_LLM_MAX_RUN_TIME` (default 10m), raise `TOMOSU_LLM_CONCURRENCY` or lower `TOMOSU_LLM_MAX_FUNCTIONS` |
| Settings page: `... is set by the environment variable ...` | That value comes from where the engine is started (shell, Docker, Kubernetes); change it there |
| `.env ... is tracked by git` | Your `.env` may hold a key: `git rm --cached .env` (it is already in `.gitignore`) |
| Build fails in a tree-sitter package | No C compiler. macOS: `xcode-select --install`. Debian: `apt install build-essential` |
| `port is already allocated` | Something else holds 7600, 8000, 4317 or 4318 |
| localhost:7600 doesn't load | Wait a minute, then check `docker compose -f demo/docker-compose.yml ps` lists **engine** as running |
| Services appear but nothing links to code | Give it another minute of traffic; confirm `service.version` matches an index |
