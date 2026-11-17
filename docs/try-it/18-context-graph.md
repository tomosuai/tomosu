# Try it: the Production Context Graph

The **Context graph** page shows how your code and production connect: repositories, functions, the endpoints that run them, the services and dependencies they call, and the findings on them. You do not need to read any code.

## What you need

- The demo running (guide 1: `docker compose -f demo/docker-compose.yml up -d`), or `tomosu run` with your own code indexes and OpenTelemetry data.

## Steps

1. Open the console and click **Context graph** in the left menu (under Work, below Runtime).
2. You start on the **System map**: three columns — **Business areas** (Checkout, Orders, Products…), the **Services** that serve them, and what they **Depend on** (databases, caches, outside APIs). Each area shows its traffic and error rate; a red number in a corner counts its open findings. Health checks, metrics and shared code are folded into one **Platform** box.
3. The first column, **Needs you**, lists what needs a person, highest impact first: **Fix now** (problems production shows, or a merged fix that disappeared), **Prevent** (code findings before they reach production), **In flight** (fix pull requests waiting), **Unblock** (setup gaps, such as a service with no code index), **Rules** (rules your team keeps rejecting, your rules waiting in shadow) and **Contribute** (rejected findings ready to send, pull requests waiting to be created). A colored line runs from each card to the area or service it affects. The button on a card opens the finding (or pull request), so you read the reasoning before accepting. Hover a card to see why it ranks there; **+N more** shows the rest. Add `?actions=off` to the address to hide the column.
4. Click an area, for example **Checkout**. You see its endpoints, the functions behind them (those with findings first) and what that code reaches. The trail at the top (**System › Checkout**) takes you back.
5. Click a function or endpoint to see the detailed code view around it; change **Depth** there to see more or fewer steps. The **Repository** picker at the top switches the whole graph to another repository.
6. The window keeps a standard size. Use the icons in its top-right corner: zoom out, fit, zoom in and full screen (Esc closes it). Drag to move around.
7. Across the top, **Code** and **Production** are on. **Infrastructure**, **History**, **Community** and **Learning Signals** have a lock: click one to see what the paid graph adds.
8. Below the graph, **In this view** cards follow the level you are on: business areas, services and dependencies on the system map; endpoints and functions with findings in an area; the full detail at the code level. The page updates itself every 15 seconds; the green **Live** badge shows when.
9. Open any finding: **How this connects** shows its path to production. Open a service: the **Map** card links to the graph.
10. Under **Export**, download the current view as **JSON**, **GraphML** or **Cypher** (for your own Neo4j).

**Areas are worked out for you** from endpoint paths (`/orders` → Orders), folder and module names, and which code calls what. To rename, merge or split them, put an `areas.yaml` in the engine's data folder:

```yaml
areas:
  Payments: ["/checkout", "payments/", "billing"]   # an endpoint path, a folder, or an area name
```

From the terminal:

```bash
tomosu graph --engine http://localhost:7600                          # a summary, with the business areas
tomosu graph --engine http://localhost:7600 --view system --format json   # the system map
tomosu graph --engine http://localhost:7600 --view area --area Checkout  # one area
tomosu graph --engine http://localhost:7600 --actions                   # what needs you, highest impact first
tomosu graph --engine http://localhost:7600 --format cypher --out g.cypher
tomosu graph --index-dir ./indexes                                     # code only, no engine
```

## What working looks like

- The demo's `shop` service is linked to `demo/shop`, and `POST /checkout` is linked to its function.
- The tiles count services linked to code and endpoints linked to functions; anything not linked is a gap that **Setup health** explains.
- With more than 5 repositories, a banner says which ones are shown (those production runs first) and that the rest are in the paid graph.
- Nothing is sent anywhere: the graph is built inside the engine.

## Start over

Nothing to reset: the graph is rebuilt from the engine's data every 30 seconds.
