# Try it: the Production Context Graph

The **Context graph** page shows how your code and production connect: repositories, functions, the endpoints that run them, the services and dependencies they call, and the findings on them. You do not need to read any code.

## What you need

- The demo running (guide 1: `docker compose -f demo/docker-compose.yml up -d`), or `tomosu run` with your own code indexes and OpenTelemetry data.

## Steps

1. Open the console and click **Context graph** in the left menu (under Work, below Runtime).
2. The graph starts from your busiest service. Columns go left to right: **Code**, **Functions**, **Endpoints**, **Services**, **Dependencies**, **Findings and fixes**. A red outline means open findings on that node; red dashed lines join a finding to where it was found.
3. Click any box to start from it instead. The panel on the right shows its details and a link to its own page.
4. Change **Depth** to see more or fewer steps around it. Large graphs stay in a window of fixed size: drag to move around, use **−**, **Fit** and **+** to zoom, and **Full screen** to explore the whole graph (Esc closes it; the page does not refresh while it is open).
5. Across the top, **Code** and **Production** are on. **Infrastructure**, **History**, **Community** and **Learning Signals** have a lock: click one to see what the paid graph adds and how to unlock it.
6. Below the graph, **In this view** cards list the services (requests, errors, p95, the commit they run), endpoints (and the function handling each), dependencies called, open findings with their fix, and the code. The page updates by itself every 15 seconds, like Runtime; the green **Live** badge shows the time of the last update.
7. Open any finding: below the change there is a **How this connects** card (function → endpoint → service → what it calls). Open a service: the **Map** card links to the graph.
8. Under **Export**, download the view as **JSON**, **GraphML** (opens in Gephi, yEd or Cytoscape) or **Cypher** (load it into your own Neo4j with `cypher-shell`).

From the terminal:

```bash
tomosu graph --engine http://localhost:7600                          # a summary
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
