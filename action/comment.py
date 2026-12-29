# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: Apache-2.0

"""Renders the scan JSON as a pull request comment: a summary line, then one
collapsible entry per finding with its risk and drop-in fix. The comment
carries pre-merge results only; runtime evidence is never included."""
import json
import sys

MAX = 20


def main(path, name):
    report = json.load(open(path))
    findings = report.get("findings", [])
    marker = "<!-- reliability-scan-summary -->"
    model_line = (report.get("model") or {}).get("summary_line", "")
    if not findings:
        print(f"{marker}\n### {name}: no reliability findings on the changed lines")
        if model_line:
            print(f"\n<sub>{model_line}</sub>")
        return
    lines = [marker, f"### {name}: {len(findings)} reliability finding{'s' if len(findings) != 1 else ''} on the changed lines", ""]
    for f in findings[:MAX]:
        loc = f.get("location", {})
        where = f"`{loc.get('file')}:{loc.get('start_line')}`"
        if loc.get("symbol"):
            where += f" in `{loc['symbol']}`"
        label = {"pre-merge": "Pre-merge review", "runtime": "Runtime", "pre-merge+runtime": "Pre-merge + Runtime"}.get(f.get("origin"), f.get("origin", ""))
        lines.append(f"<details><summary><b>{f.get('check_id')}</b> · {where} · {label}</summary>\n")
        if f.get("check_id", "").startswith("ai."):
            lines.append("_AI-suggested by your own model, not by a rule; unverified._\n")
        lines.append(f"**Risk.** {f.get('risk', '')}\n")
        model = f.get("model") or {}
        if model.get("verdict") == "doubtful":
            lines.append(f"_Model: doubtful, ranked lower: {model.get('reason', '')}_\n")
        elif model.get("verdict") == "fix-unsuitable":
            lines.append(f"_Model: the template fix may not suit this code: {model.get('reason', '')}_\n")
        fix = f.get("fix") or {}
        if fix.get("patch") and fix.get("kind") != "ai-draft":
            lines.append("**Fix** (drop-in; unverified until your tests pass):\n")
            lines.append("```diff\n" + fix["patch"].rstrip() + "\n```")
            if fix.get("behavior_note"):
                lines.append(f"\n_{fix['behavior_note']}_")
        elif fix.get("kind") == "ai-draft" and fix.get("patch"):
            lines.append("**AI-drafted fix** (from your own model; verified like a template fix, still unverified until your tests pass):\n")
            lines.append("```diff\n" + fix["patch"].rstrip() + "\n```")
        elif fix.get("guidance"):
            lines.append(f"**How to fix.** {fix['guidance']}")
        alt = model.get("alternative_fix") or {}
        if alt.get("patch"):
            lines.append("\n**Alternative AI-drafted fix** (the template fix above is unchanged):\n")
            lines.append("```diff\n" + alt["patch"].rstrip() + "\n```")
        if model.get("steps"):
            lines.append("\n<details><summary>Why (agent steps)</summary>\n\n" + "\n".join(f"- {s}" for s in model["steps"]) + "\n</details>")
        lines.append("\n</details>\n")
    if len(findings) > MAX:
        lines.append(f"…and {len(findings) - MAX} more in the code scanning results.")
    if model_line:
        lines.append(f"\n<sub>{model_line}</sub>")
    print("\n".join(lines))


if __name__ == "__main__":
    main(sys.argv[1], sys.argv[2] if len(sys.argv) > 2 else "Reliability")
