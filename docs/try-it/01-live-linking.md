# Try it: production data linked to code

**What you'll see:** a small online shop running on your computer, with simulated customers using it. Its OpenTelemetry data flows into the engine. The engine shows each part of the shop (checkout, quotes, orders), how fast and reliable it is, and **which function in the code handles it**. It also shows that stopping the engine never disturbs the shop.

**Time:** about 15 minutes. The first start takes 5–10 minutes while Docker downloads and builds everything; later starts take under a minute.

**You don't need to know how to program.** You'll copy and paste a few commands.

---

## 1. One-time setup

1. **Install Docker Desktop:** download it from <https://www.docker.com/products/docker-desktop/>, install it and open it. Wait until it says it's running (on a Mac, the whale icon in the menu bar stops animating). It's free for personal use and small companies.
2. **Download the code:** go to <https://github.com/tomosuai/tomosu>, signed in to GitHub. Click the green **Findings** button, then **Download ZIP**. Unzip it somewhere easy, such as your Desktop. You'll get a folder called `tomosu-main`.
3. **Open a terminal in that folder:**
   - **Mac:** open the **Terminal** app (Applications → Utilities). Type `cd` and a space, drag the `tomosu-main` folder into the Terminal window, and press Enter.
   - **Windows:** open the folder in File Explorer. Click the address bar, type `powershell`, and press Enter.

## 2. Start everything

Paste this into the terminal and press Enter:

```
docker compose -f demo/docker-compose.yml up -d --build
```

It prints a lot while it builds; that's normal. It's done when you see lines ending in `Started` and get your prompt back.

This starts six small programs:

| Program | Plays the part of |
|---|---|
| **shop** | your company's service: a web shop with six reliability problems deliberately planted in it |
| **partners** | the outside services it depends on (payments, pricing, an AI provider). They are sometimes slow, fail, or say "too many requests", like real ones. |
| **loadgen** | customers using the shop, a few requests a second |
| **collector** | the standard OpenTelemetry Collector that companies already run. It sends a copy of everything to the engine. |
| **engine** | tomosu |

## 3. Look at it

Open <http://localhost:7600> in your browser. Give it about a minute to fill in; the page refreshes by itself every 15 seconds.

**On the Services page you should see:**

- Two services, **demo / shop** and **demo / partners**, with request counts going up.
- **Errors** and **p95** (how long the slowest 5% of requests take). Partners shows a few percent errors, because it's set up to fail sometimes.
- **Endpoints linked to code:** shop says **7 of 7**, partners **4 of 4**.
- **Code index** says `version`. That means the engine matched the running version of each service to the exact code it was built from.

**Click "demo / shop".** You should see:

- **Endpoints:** each part of the shop, such as `POST /checkout` or `GET /orders`, with its speed and errors. The **Findings** column names the file, line and function that handles it, for example `app.py:65 checkout`. It also says how the link was made (`http-route`) and how sure it is (`confidence 90%`).
- `GET /quote/{sku}` has a p99 of about **3 seconds**. The pricing partner sometimes hangs, and the shop's code doesn't set a time limit. That's one of the planted problems.
- `POST /checkout` is slow at the high end too. When payments fail, the code retries immediately, with no pause and no protection against charging twice.
- **Dependencies it calls:** the shop's calls to payments, pricing and the AI provider. Notice the **429** responses ("too many requests") from the AI provider.
- **Log messages:** what the shop logged, with the values hidden (`payment attempt <num> failed`), each linked to the exact line that wrote it. AI prompts and answers are never stored, only the event names.

## 4. Things to try

**Stop the engine and watch the shop carry on.** Paste:

```
docker compose -f demo/docker-compose.yml stop engine
```

The engine page stops loading, which is expected. The shop keeps working: open <http://localhost:8000/health> and you'll see `{"ok":true}`. Now start the engine again:

```
docker compose -f demo/docker-compose.yml start engine
```

Reload <http://localhost:7600> after about 20 seconds. Everything is back, history included.

**See the problems in the code before it ships.** Paste:

```
docker compose -f demo/docker-compose.yml run --rm --entrypoint tomosu engine scan /src/shop
```

It lists 17 findings in the shop's code, each with the line, the risk and how to fix it. Twelve are the problems you just saw in the live numbers, including a duplicate sign-up reported as success and a bad order message redelivered forever; the other five say the shop has no rate limiting, retries OpenAI quota errors as if they were rate limits, keeps a price cache and an in-memory queue with no size limit, and makes a model call outside a trace span. The [next guide](02-runtime-findings.md) shows the engine spotting them in the live data.

**Optional automatic check:** on a Mac or Linux, `scripts/check-demo.sh` prints a summary of what's linked and ends with `OK`.

## 5. Stop and clean up

```
docker compose -f demo/docker-compose.yml down -v
```

This stops everything and deletes the demo's data. Nothing else on your computer is changed. You can also uninstall Docker Desktop if you don't need it anymore.

---

## If something goes wrong

| What you see | What to do |
|---|---|
| `docker: command not found` or `Cannot connect to the Docker daemon` | Docker Desktop isn't running. Open it, wait until it's ready, and try again. |
| `port is already allocated` | Something else on your computer uses port 7600 or 8000. Quit it, or restart your computer, and try again. |
| The page at localhost:7600 doesn't load | Wait a minute after starting. Then check that `docker compose -f demo/docker-compose.yml ps` lists **engine** as running. |
| Services show but nothing says "linked" | Wait another minute for traffic. If it persists, send me the output of `docker compose -f demo/docker-compose.yml logs engine`. |
| The build fails partway | Run the start command again. A slow network sometimes interrupts downloads. |

This guide is checked automatically on a fresh machine for every change: GitHub runs these same steps and fails if the engine doesn't link the shop's traffic to its code.
