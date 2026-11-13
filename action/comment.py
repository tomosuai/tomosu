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
    if not findings:
        print(f"{marker}\n### {name}: no reliability findings on the changed lines")
        return
    lines = [marker, f"### {name}: {len(findings)} reliability finding{'s' if len(findings) != 1 else ''} on the changed lines", ""]
    for f in findings[:MAX]:
        loc = f.get("location", {})
        where = f"`{loc.get('file')}:{loc.get('start_line')}`"
        if loc.get("symbol"):
            where += f" in `{loc['symbol']}`"
        label = {"pre-merge": "Pre-merge review", "runtime": "Runtime", "pre-merge+runtime": "Pre-merge + Runtime"}.get(f.get("origin"), f.get("origin", ""))
        lines.append(f"<details><summary><b>{f.get('check_id')}</b> · {where} · {label}</summary>\n")
        lines.append(f"**Risk.** {f.get('risk', '')}\n")
        fix = f.get("fix") or {}
        if fix.get("patch"):
            lines.append("**Fix** (drop-in; unverified until your tests pass):\n")
            lines.append("```diff\n" + fix["patch"].rstrip() + "\n```")
            if fix.get("behavior_note"):
                lines.append(f"\n_{fix['behavior_note']}_")
        elif fix.get("guidance"):
            lines.append(f"**How to fix.** {fix['guidance']}")
        lines.append("\n</details>\n")
    if len(findings) > MAX:
        lines.append(f"…and {len(findings) - MAX} more in the code scanning results.")
    print("\n".join(lines))


if __name__ == "__main__":
    main(sys.argv[1], sys.argv[2] if len(sys.argv) > 2 else "Reliability")
