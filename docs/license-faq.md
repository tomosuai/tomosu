# Tomosu and the AGPL: answers for your legal team

**The short answer:** using Tomosu inside your company, unchanged, puts no obligations on you. Your
code and your findings stay yours, and the files you are likely to copy from us are Apache-2.0. The
AGPL asks something of you if you give the engine to others, changed or not, or if you change it and
let others use it over a network.

This page explains the licenses in plain words. It is not legal advice; the license texts
([`LICENSE`](../LICENSE), [`ADDITIONAL-TERMS.md`](../ADDITIONAL-TERMS.md) and
[`rules/LICENSE`](../rules/LICENSE)) are what apply.

## What is licensed how?

| Part | License |
|---|---|
| The engine (`engine/`) | GNU Affero General Public License, version 3 only (AGPL-3.0-only), with the additional terms in `ADDITIONAL-TERMS.md` |
| The community rules (`rules/`), and rules sent from the product (`contributions/`) | Apache-2.0, permanently |
| The GitHub Action (`action/`), the demo (`demo/`), the documentation (`docs/`), the MCP install packages (`packaging/`), `setup.sh` and `scripts/` | Apache-2.0 |

## Can we use Tomosu at work, for free?

Yes. You can run the engine in your own environment, for any number of repositories, services and
people, without paying and without asking us.

## Does running the engine create any obligations for us?

Not if you run it unchanged. Installing it, running it for your teams, and connecting it to your
OpenTelemetry Collector, CI, IDEs and coding agents needs nothing from you.

## Does scanning our code make our code AGPL?

No. The engine reads your code as input. Reading, indexing or scanning a program does not make it
part of the engine, and the AGPL does not apply to it.

## Are the findings, fixes and reports covered by the AGPL?

No. The AGPL covers the engine's own code, not what it produces about your code. Findings, reports,
SARIF files and the fixes it suggests are yours to use, change and keep, in public or private
repositories. Fix templates in the community rules are Apache-2.0. Fixes
can also come from Pro rules, which are proprietary and covered by your Tomosu agreement, or from
the model you choose, whose provider's terms may apply; the AGPL does not cover those either.

## Do our tools become AGPL if they talk to the engine?

No. Your OpenTelemetry Collector, CI pipelines, IDE plugins and agents run as separate programs and
talk to the engine over the network, the command line, the API or MCP. Talking to a program this
way does not make your program part of it.

## What if we change the engine?

- **Only for your own use:** if nobody outside your organization uses the changed engine, you do not
  have to publish anything. If your own staff use it over a network, the AGPL says they must be able
  to get its source; that is all.
- **If you give the changed engine to others, or let others use it over a network:** you must make
  the source of your changed engine available to them under the AGPL. This covers your changes to the
  engine, not the rest of your systems. You must also follow the
  [additional terms](../ADDITIONAL-TERMS.md): keep the copyright notices and the Tomosu attribution,
  mark your version as modified and give it a different name.

## What if we pass on the engine unchanged?

If you give a copy to someone outside your organization, for example inside an appliance or an
image you ship, the AGPL applies to that copy: include the license, the additional terms and the
notices, and provide the engine's source or a way to get it, as the AGPL describes.

## Can we build the engine into our own product?

- **Next to your product, as a separate program** that your product talks to: yes, with no
  obligations for your product's code. If you ship the engine with it, the answers above apply to
  the engine.
- **Inside your product**, for example by importing engine packages into your own code: then the
  combined product must be released under the AGPL, or you can buy a commercial license (below).

## Which files can we copy into our own repositories?

Everything you are likely to copy is Apache-2.0: the GitHub Action, the Collector and Docker
Compose examples in `demo/`, the examples in `docs/`, the MCP install packages in `packaging/`,
`setup.sh` and `scripts/`. Apache-2.0 lets you
use, change and include them in your own code, private or public, keeping the license notice.

## Can we reuse the community rules?

Yes, in any tool or product, under Apache-2.0. Released rules stay under Apache-2.0 permanently.

## Can we use the Tomosu name?

You can say truthfully that you use Tomosu. The licenses do not grant rights to the Tomosu name or
logo for anything else, such as naming a modified version; see `TRADEMARKS.md`.

## Our policy does not allow AGPL software. What can we do?

Tomosu AI Inc offers the engine under a commercial license for organizations that cannot use the
AGPL. Contact us at https://tomosu.ai.

## How does the engine handle our code and data?

The engine runs in your environment. See [`PRIVACY.md`](PRIVACY.md) for how it handles code and data,
and the settings you control.
