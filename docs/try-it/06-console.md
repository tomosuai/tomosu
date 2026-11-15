# Try it: the console

**What you'll see:** the engine's web console. You'll use the left menu, the dashboard, the settings, the rules editor, the code-host integrations, and the way to turn a rejected finding into a contribution.

**Time:** about 15 minutes.

**You don't need to know how to program.** You'll copy and paste a few commands and click around a web page.

---

## 1. One-time setup

If you followed an earlier guide, you're already set up. Skip to step 2.

Otherwise, do **section 1 of [guide 1](01-live-linking.md#1-one-time-setup)**: install Docker Desktop, download the code and open a terminal in the `tomosu-main` folder.

If you downloaded the code before this guide existed, download it again.

## 2. Start the demo

```
docker compose -f demo/docker-compose.yml up -d --build
```

Wait two minutes, so the demo shop gets some traffic. Then open <http://127.0.0.1:7600/dashboard>.

To make changes, click **Unlock to make changes** at the top once and type the demo's key, `demo-token-change-me`. The browser then stays unlocked; no form asks for the key again.

## 3. The menu

On the left there is a narrow bar of icons with the logo at the top. Point at it and it opens, showing the names: Dashboard, Pre-Merge, Runtime, Findings, Rules, Agent, Contributions, Connect, Indexes & storage, Settings, Setup health. Click **Keep open** at the bottom to pin it open; click it again to let it fold away.

## 4. The dashboard

**What to look at:**

- **The figures at the top:** open findings, with a thin bar under it for critical (red), high (amber) and low (grey), findings seen in production, the share accepted, median time to fix, scans and model requests. Hover the bar or the accepted figure for the exact counts.
- **The charts.** Point at a line or a bar to see its numbers, and open **Table** under a chart to read them as a table. Charts that need data the demo doesn't produce yet say so.
- **Recent operations**, at the bottom, lists what the engine did.
- **The filters** above the figures: change the period, or pick the service `shop`.

## 5. Reject a finding and offer it as a contribution

1. Click **Findings**. On any finding, click the small **✗** at the right and pick *False positive: the code is fine*.
2. The page now offers to **contribute it as a negative example**. Click that link.
3. You'll see **exactly what would be sent**: a title, a description and the code. Edit the code box to remove anything specific (in real use: names, addresses, secrets).
4. Leave **Send to** as `bundle`, fill in a sign-off like `Ana B <ana@example.com>`, tick the **Developer Certificate of Origin** box, and click **Send contribution**.
5. The **Contributions** page lists it as *saved as a bundle*. Nothing left your computer: in real use, the bundle goes to the rules maintainers, or the engine opens a pull request on your private rules repository.

Back on the **Dashboard**, the rejection appears in *Accepted and rejected* and *Why findings were rejected*.

## 6. Edit a rule

1. Click **Rules**. Search for `external-call-timeouts` and open **01.external-call-timeouts**. You can see the full definition.
2. Click **Customize (copy to my rules)**. You now have your own copy, `01.external-call-timeouts.custom`, in *shadow* (evaluated but never shown).
3. In the editor, change the `name:` line and click **Test on its examples and my code**. The message says whether it passes its examples and where it matches the demo's code.
4. Click **Validate, test and save**. A **Versions** list appears. Click **Roll back** next to version 1 to restore the original.

## 7. Settings

1. Click **Settings**. Every setting is listed with its value and where it came from: *default*, *config*, *env* or *.env*.
2. The page shows only the essentials. Click **All settings** at the top right, change **llm.max_calls** to `10` and click **Validate and save**. The page says where it was saved. The change applies when the engine restarts.
3. Try an invalid value, such as `ten`. The page refuses it and saves nothing.
4. On the **Dashboard**, *Recent operations* now lists the change. That list is the audit log.

## 8. Connect and setup health

- **Connect** (formerly Integrations) has two parts. **Code: GitHub** is for sign-in, branch scans and fix pull requests. **Production: OpenTelemetry** points to **Setup health**, which shows whether data is arriving, the addresses to send it to, and step-by-step instructions (in the demo it says **Receiving data**). The listen address, ports and index folder are the first section of **Settings**. (Pull request comments from CI are set up from the command line with `tomosu publish`; see [integrations.md](../integrations.md).)
- **Indexes & storage** lists the code indexes the engine loaded.
- **Setup health** lists what the engine checked about its own setup, with the fix for anything missing.

## 9. Reset and stop

```
docker compose -f demo/docker-compose.yml down -v
```

## What "working" looks like

- The left menu opens on hover and stays open when pinned.
- The dashboard shows figures and charts with tooltips and tables.
- A rejected finding becomes a contribution only after you review it, sign off and press send.
- A customized rule can be tested, saved, versioned and rolled back.
- Settings are validated before saving, and every change appears in Recent operations.
